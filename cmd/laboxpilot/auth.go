package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gitea.vlab.bzh/vLab-BZH/vBlogLib/auth"
)

// authentication prépare l'authentification de l'interface : comptes locaux et/ou
// OIDC derrière une même session (modèle d'upandown). Mode none : aucune
// authentification intégrée, le reverse proxy s'en charge.
func authentication(ctx context.Context, mode, dataDir, registration string) (*auth.Auth, *auth.Accounts, error) {
	if mode == "none" {
		slog.Warn("aucune authentification intégrée (AUTH_MODE=none) : à réserver à un reverse proxy qui authentifie")
		return nil, nil, nil
	}
	if mode != "local" && mode != "oidc" && mode != "both" {
		return nil, nil, fmt.Errorf("AUTH_MODE %q inconnu (local, oidc, both ou none)", mode)
	}
	accounts, err := auth.OpenAccounts(dataDir)
	if err != nil {
		return nil, nil, err
	}
	secret, err := auth.LoadSecret(os.Getenv("SESSION_SECRET"), dataDir)
	if err != nil {
		return nil, nil, err
	}
	ttl, err := time.ParseDuration(env("SESSION_TTL", "24h"))
	if err != nil || ttl < 5*time.Minute {
		return nil, nil, errors.New("SESSION_TTL invalide (ex. 24h, minimum 5m)")
	}
	secureCookies := strings.HasPrefix(publicURL(), "https://") || strings.HasPrefix(os.Getenv("OIDC_REDIRECT_URL"), "https://")
	sessions := auth.NewSessions(secret, ttl, secureCookies)
	sessions.CookiePrefix = "laboxpilot" // cookies propres à l'app (laboxpilot_session, laboxpilot_oidc)

	a := auth.New(&auth.Auth{
		Accounts:     accounts,
		Sessions:     sessions,
		Local:        mode == "local" || mode == "both",
		Registration: func() string { return registration },
		OIDCName:     env("OIDC_NAME", "SSO"),
	})
	if a.Local {
		if user := os.Getenv("ADMIN_USER"); user != "" {
			pass := secretEnv("ADMIN_PASSWORD")
			if pass == "" {
				return nil, nil, errors.New("ADMIN_USER défini sans ADMIN_PASSWORD")
			}
			if err := accounts.EnsureAdmin(user, pass); err != nil {
				return nil, nil, fmt.Errorf("administrateur initial : %w", err)
			}
		}
		if accounts.NeedsSetup() {
			slog.Warn("aucun administrateur : le premier compte créé depuis la page de connexion le deviendra ; ADMIN_USER et ADMIN_PASSWORD l'imposent")
		}
	}
	if mode == "local" {
		return a, accounts, nil
	}

	cfg := auth.Config{
		Issuer:       os.Getenv("OIDC_ISSUER"),
		ClientID:     os.Getenv("OIDC_CLIENT_ID"),
		ClientSecret: secretEnv("OIDC_CLIENT_SECRET"),
		RedirectURL:  os.Getenv("OIDC_REDIRECT_URL"),
		Scopes:       fields(env("OIDC_SCOPES", "openid profile email groups")),
		GroupsClaim:  env("OIDC_GROUPS_CLAIM", "groups"),
		SessionTTL:   ttl,
		Secret:       secret,
		Sessions:     sessions,
	}
	cfg.AllowedGroups = fields(os.Getenv("OIDC_ALLOWED_GROUPS"))
	if cfg.EndSession, err = strconv.ParseBool(env("OIDC_LOGOUT", "true")); err != nil {
		return nil, nil, errors.New("OIDC_LOGOUT invalide (true ou false)")
	}
	policy := auth.OIDCPolicy{AdminGroups: fields(os.Getenv("OIDC_ADMIN_GROUPS")), AdminEmails: fields(os.Getenv("OIDC_ADMIN_EMAILS"))}
	cfg.Provision = func(u auth.User, groups []string) (auth.User, error) { return accounts.UpsertOIDC(u, groups, policy) }
	o, err := auth.NewOIDC(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	a.OIDC = o
	clientAuth := "client_secret_basic"
	if cfg.ClientSecret == "" {
		clientAuth = "aucune (client public, PKCE seul : OIDC_CLIENT_SECRET absent)"
	}
	slog.Info("authentification OIDC activée", "issuer", cfg.Issuer, "client_id", cfg.ClientID,
		"client_auth", clientAuth, "groups", cfg.AllowedGroups, "admin_groups", policy.AdminGroups)
	return a, accounts, nil
}

// publicURL : PUBLIC_URL, sinon l'origine de OIDC_REDIRECT_URL, sinon vide.
func publicURL() string {
	if v := os.Getenv("PUBLIC_URL"); v != "" {
		return strings.TrimRight(v, "/")
	}
	if u, err := url.Parse(os.Getenv("OIDC_REDIRECT_URL")); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return ""
}

// secretEnv lit un secret dans NOM, ou dans le fichier désigné par NOM_FILE.
func secretEnv(name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	if f := os.Getenv(name + "_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			fatal(fmt.Errorf("%s_FILE illisible : %w", name, err))
		}
		return strings.TrimSpace(string(b))
	}
	return ""
}

// fields découpe une liste séparée par des espaces ou des virgules.
func fields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
}

// envBool lit un booléen ; une valeur illisible est une erreur de configuration.
// envDuration lit une durée (ex. 30m, 1h, 4h) ; 0 signifie « jamais ».
func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if v == "0" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute {
		fatal(fmt.Errorf("%s invalide (ex. 30m, 1h ; 0 pour jamais ; minimum 1m)", key))
	}
	return d
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		fatal(fmt.Errorf("%s invalide (true ou false)", key))
	}
	return b
}
