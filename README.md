# laBoxPilot

**laBoxPilot donne à un assistant IA (Claude, Codex, Gemini…) des machines de travail jetables et isolées, pilotées par MCP, et à l'administrateur la console qui va avec.**

Chaque *instance* est un conteneur Docker durci (Debian ou Ubuntu) avec son réseau, son volume `/work` persistant et ses droits. L'assistant y exécute des commandes et y lit ou écrit des fichiers par le protocole MCP, avec un jeton limité à cette instance. Toute action, de l'assistant comme de l'interface, est inscrite dans un journal d'audit chaîné. L'interface web gère le reste : création, ressources, réseaux, ports, snapshots, consoles, supervision.

Pour situer : laBoxPilot joue pour des conteneurs, à petite échelle, le rôle de vCenter (inventaire, cycle de vie, snapshots, console) et de NSX (segments isolés, routage, exposition), avec un point d'entrée MCP par machine à la place d'un accès SSH.

## Quésako ?

- Laisser un LLM **installer, compiler, tester, administrer** dans un vrai système Linux sans lui ouvrir le poste ou le serveur de l'utilisateur.
- **Cloisonner** : une instance par projet ou par assistant, un jeton par instance, réseaux internes par défaut, root et Internet accordés au cas par cas par un administrateur.
- **Revenir en arrière** : snapshots automatiques avant chaque changement de configuration, restauration en un clic d'un état et de la configuration d'époque.
- **Garder la trace** : journal d'audit inaltérable (chaîne SHA-256), consoles enregistrées et rejouables, activité MCP visible en direct.

## Fonctions

| Fonction | En bref | Détail |
|---|---|---|
| Instances | conteneur durci par instance : RAM, vCPU et processus modifiables à chaud dans la limite des maximums fixés par l'administrateur, description, démarrage/arrêt, fichiers compose et Dockerfile équivalents | [guide](doc/fonctions.md#instances-et-interface) |
| Accès root | commandes root (`apt install`…) par `docker exec -u root`, capacités minimales, accordé par un administrateur | [guide](doc/fonctions.md#acces-root) |
| systemctl | services (`systemctl enable`) relancés au démarrage sans systemd ; installation selon la distribution | [guide](doc/fonctions.md#systemctl-et-services) |
| Forward | `ip_forward` + `NET_ADMIN` pour faire d'une instance un routeur ou un pare-feu | [guide](doc/fonctions.md#routage-ip-forward) |
| Réseaux façon NSX | réseau propre par instance, réseaux partagés internes (est-ouest) | [guide](doc/fonctions.md#reseaux-facon-nsx) |
| Accès Internet | interdit par défaut, ouvert par instance sur son réseau propre | [guide](doc/fonctions.md#acces-internet) |
| Ports et adresses d'exposition | publication `IP:HÔTE:CONTENEUR` sur 127.0.0.1, 0.0.0.0 ou une IP nommée de l'hôte | [guide](doc/fonctions.md#ports-publies-et-adresses-dexposition) |
| Volumes | `/work` persistant (volume nommé ou dossier de l'hôte), volumes supplémentaires | [guide](doc/fonctions.md#volume-work) |
| Snapshots | `docker commit` manuel ou automatique, restauration, clonage | [guide](doc/fonctions.md#snapshots) |
| Time navigator | frise des snapshots, diff de configuration, restauration sur place ou dans une nouvelle instance | [guide](doc/fonctions.md#time-navigator) |
| Vue Topologie | schéma live hôte / réseaux / conteneurs / ports / volumes, export Excalidraw | [guide](doc/fonctions.md#vue-topologie-et-export-excalidraw) |
| Console web | terminal dans le navigateur, sessions persistantes, enregistrées, rejouables, supervisables | [guide](doc/fonctions.md#console-web-et-sessions) |
| Journal et pastille | audit chaîné, journal en direct, flash par appel MCP sur chaque carte | [guide](doc/fonctions.md#journal-et-pastille-dactivite) |
| Accès MCP | point d'entrée `/mcp/<instance>`, jetons limités, instructions par client | [guide](doc/fonctions.md#acces-mcp-et-jetons) |
| Interface | menu latéral à icônes, épinglable (repli automatique), thème clair/sombre, fenêtre « À propos » (version, hôte Docker) | [guide](doc/fonctions.md#menu-lateral-et-a-propos) |
| Paramètres | compte, jetons, utilisateurs, adresses, maintenance (orphelins, purge du journal et des sessions) | [guide](doc/fonctions.md#parametres) |
| Authentification | comptes locaux, OIDC (PKCE), ou reverse proxy | [guide](doc/fonctions.md#authentification-et-oidc) |

**Documentation** : [guide des fonctions](doc/fonctions.md) · [FAQ](doc/faq.md) · [spécification](SPEC.md).

## Fonctionnement

```
Claude --HTTPS + jeton--> /mcp/<instance> (laBoxPilot) --API Docker--> docker-proxy --> Docker
                                                                       |
                                              conteneur « laboxpilot-<instance> » (agent, non-root, /work)
```

Chaque instance a son conteneur, son réseau Docker et son volume. Le serveur ne reçoit jamais le socket Docker, seulement un proxy filtrant.

## Droits

Un administrateur voit et gère tout. Un utilisateur gère les instances qu'il a créées et les jetons qu'il a émis, limités à ses instances (la portée « toutes » est réservée aux administrateurs). Une instance créée en CLI n'a pas de propriétaire : seuls les administrateurs la voient. Un jeton MCP ne peut ni gérer les jetons ni les comptes. Les actions de l'interface (préfixe `ui:`) sont dans le même journal d'audit chaîné que les appels MCP.

## Démarrage

```bash
cp .env.example .env                          # adapter PUBLIC_URL
# vBlogLib (dépôt privé) : netrc avec un jeton Gitea read:repository, lu au build (secret gitea_netrc)
printf 'machine gitea.vlab.bzh\nlogin <compte>\npassword <jeton>\n' > gitea.netrc && chmod 600 gitea.netrc
docker compose up -d --build                  # images d'instances (debian, ubuntu), serveur + proxy
docker compose exec laboxpilot /laboxpilot instance create dev --distro debian
docker compose exec laboxpilot /laboxpilot token create --name claude --instance dev --ttl 720h
```

`token create` affiche le jeton **une seule fois** (il n'est conservé que haché) et la ligne à copier dans Claude Code :

```bash
claude mcp add --transport http vm-dev https://laboxpilot.example.org/mcp/dev \
  --header "Authorization: Bearer lbp_..."
```

## Clients MCP

Bouton « Connecter un assistant » d'une instance : création d'un jeton limité à l'instance et instructions prêtes à copier pour chaque client. État vérifié en décembre 2026 sur la documentation des éditeurs :

| Client | Jeton Bearer | Mise en place |
|---|---|---|
| Claude Code | oui | `claude mcp add --transport http ... --header "Authorization: Bearer ..."` |
| claude.ai, Claude Desktop, mobile | oui (en-tête de requête sur connecteur personnalisé) | Paramètres › Connecteurs ; URL joignable depuis Internet |
| ChatGPT (application) | **non** : OAuth ou aucune authentification | non pris en charge |
| Codex (CLI, IDE) | oui | `codex mcp add ... --bearer-token-env-var` |
| API Responses d'OpenAI | oui | outil `mcp` avec `headers` |
| Mistral Le Chat / Vibe (connecteur) | oui (détection Bearer, non essayée) | connecteur MCP personnalisé, administrateur |
| Mistral Vibe CLI | oui | `[[mcp_servers]]` avec `headers` |
| Gemini CLI | oui | `gemini mcp add --transport http --header ...` |
| VS Code, Cursor et autres | oui | `mcp.json` avec `headers` |

Sur un poste sans Traefik : `COMPOSE_FILE=docker-compose.yml:docker-compose.local.yml` dans `.env` (port 8091).
Le dossier `./data` doit appartenir à l'utilisateur 65532 : `chown -R 65532:65532 ./data`.

## CLI

| Commande | Rôle |
|---|---|
| `instance create <nom> [--distro debian\|ubuntu] [--memory Mo] [--cpus N] [--pids N] [--tools ...]` | crée et démarre une instance |
| `instance list`, `start`, `stop <nom>` | état et cycle de vie |
| `instance root <nom> [--off]` | autorise (ou retire) les commandes en root ; `--root` à la création fait de même |
| `instance ports <nom> [IP:]HÔTE:CONT[/udp] ...` | publie ces ports sur l'hôte (remplace la liste, recrée le conteneur) ; sans port : tout retirer |
| `instance mounts <nom> SOURCE:CIBLE[:ro] ...` | volumes supplémentaires (remplace la liste, recrée le conteneur) |
| `instance rm <nom> [--purge]` | supprime l'instance ; avec `--purge`, aussi son volume `/work` (irréversible) |
| `token create --name <nom> --instance <a,b\|*> [--ttl 720h]` | crée un jeton limité aux instances données |
| `token list`, `token revoke <id>` | gestion des jetons |
| `audit verify` | contrôle la chaîne du journal d'audit |
| `audit show [-n 20]` | affiche les derniers appels (jeton, instance, outil, code de sortie, arguments) |

Les commandes se lancent dans le conteneur : `docker compose exec laboxpilot /laboxpilot <commande>`. Le serveur relit les fichiers modifiés par la CLI sans redémarrer.

## Outils MCP

| Outil | Rôle |
|---|---|
| `exec` | commande `bash -lc` en tant que `agent` dans `/work`, délai 120 s par défaut (900 s au plus), sortie bornée ; `as_root: true` si l'accès root est activé |
| `read_file` | lit un fichier de `/work` (UTF-8 ou base64, 5 Mio au plus) |
| `write_file` | écrit un fichier dans `/work` (droits, dossiers créés, `overwrite`) |
| `list_dir` | liste un dossier de `/work` |

Les outils de fichiers sont confinés à `/work` ; `exec` ne l'est pas : c'est un shell complet dans le conteneur. Chaque instance peut restreindre sa liste d'outils (`--tools read_file,list_dir` pour une instance en lecture seule).

## Variables

| Variable | Défaut | Rôle |
|---|---|---|
| `LISTEN_ADDR` / `DATA_DIR` | `:8080` / `/data` | écoute et volume |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | API Docker (le compose utilise `tcp://docker-proxy:2375`) |
| `PUBLIC_URL` | `http://localhost:8080` | URL affichée par `token create` et dans l'interface |
| `AUTH_MODE` | `local` | `local`, `oidc`, `both` ou `none` (le reverse proxy authentifie) |
| `REGISTRATION` | `closed` | inscriptions locales : `closed`, `approval` ou `open` (le premier compte devient administrateur) |
| `ADMIN_USER` / `ADMIN_PASSWORD` (ou `_FILE`) | vide | impose un administrateur initial |
| `CONSOLE_RECORD_INPUT` | `false` | enregistre aussi la saisie clavier des consoles web (mots de passe tapés inclus : déconseillé) |
| `CONSOLE_DETACHED_TIMEOUT` / `CONSOLE_IDLE_TIMEOUT` | `1h` / `4h` | une console survit à la fermeture de l'onglet ; elle est fermée après ce délai sans onglet attaché, ou sans saisie (`0` = jamais) |
| `SESSION_SECRET` / `SESSION_TTL` | généré dans `DATA_DIR` / `24h` | signature et durée des sessions |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` (ou `_FILE`), `OIDC_REDIRECT_URL` | vide | fournisseur OIDC ; aussi `OIDC_SCOPES`, `OIDC_ALLOWED_GROUPS`, `OIDC_ADMIN_GROUPS`, `OIDC_ADMIN_EMAILS`, `OIDC_GROUPS_CLAIM`, `OIDC_NAME`, `OIDC_LOGOUT` |
| `WORK_ROOT` / `BIND_ROOTS` | vide / `WORK_ROOT` | dossiers de l'hôte montables par un administrateur : sur `/work` (sous-dossier de `WORK_ROOT`) ou en volume supplémentaire (sous une racine de `BIND_ROOTS`, séparées par `:`) |
| `SNAPSHOT_MAX` | `5` | snapshots gardés par instance (les automatiques les plus anciens sont purgés au-delà) |
| `HOST_ADDR_DETECT` | `true` | détecte au démarrage les adresses IP de l'hôte (conteneur jetable en réseau host lisant /proc/net) pour l'exposition des ports |
| `IMAGE_DEBIAN` / `IMAGE_UBUNTU` | `laboxpilot/debian:13` / `laboxpilot/ubuntu:24.04` | images des instances |
| `EXTRA_PACKAGES` | vide | paquets ajoutés aux images d'instances à la construction |
| `INSTANCE_MAX_MEMORY_MB` / `INSTANCE_MAX_CPUS` | vide (automatique) | maximums de mémoire (Mo) et de vCPU par instance ; vide : RAM de l'hôte moins 10 % et tous les vCPU ; plafonnés au physique ; un réglage de Paramètres › Général l'emporte |
| `MAX_BODY_MB` / `MAX_OUTPUT_KB` | `8` / `256` | MCP : taille maximale d'une requête en Mio (borne `write_file`, 5 Mio au plus, soit ~6,7 Mio en base64) ; sortie gardée par flux (stdout, stderr) pour `exec` en Kio, le surplus est jeté et signalé `truncated` |

## Développement

```bash
go vet ./... && go test ./...        # sans Docker ni port réseau : l'API Docker est simulée
bash scripts/smoke.sh                # de bout en bout avec un vrai Docker (compose, instances, MCP, audit)
KEEP=1 bash scripts/smoke.sh         # idem, sans nettoyer la pile à la fin
bash scripts/client-test.sh          # Claude Code (claude -p) contre la pile gardée en place
bash scripts/smoke.sh clean          # supprime la pile de test
go run ./cmd/laboxpilot token list   # DATA_DIR=./.devdata pour un dossier local
bash scripts/dev.sh                  # interface sur http://localhost:8092, depuis les sources, contre le Docker local
```

`smoke.sh` travaille sur une copie dans `~/laboxpilot-smoke` (Docker Desktop refuse parfois les bind mounts sous `~/Documents`), n'utilise que ses propres noms (instances `smoke` et `ubu`, port 8091) et ne conserve que les images construites.

Une seule dépendance Go : vBlogLib (v0.10.1, MIT, dépôt Gitea privé `vLab-BZH/vBlogLib`, elle-même sur la bibliothèque standard), qui fournit l'authentification (`auth` : comptes locaux, sessions, OIDC), les routes standard (`stdapi` : `/api/me`, `/api/account`, `/api/admin/users`) et le protocole MCP (`mcp`). Les jetons `lbp_` (portée par instance) restent propres à laBoxPilot (`internal/tokens`). Hors Docker, `GOPRIVATE=gitea.vlab.bzh/*` et un accès en lecture au dépôt (SSH ou `~/.netrc`) sont nécessaires. Le client Docker (`internal/docker`) parle HTTP à `DOCKER_HOST` (socket unix ou TCP).

## Versions

| Version | Date | Nouveautés |
|---|---|---|
| 1.1.0 | 2026-12-25 | Authentification, routes de compte et protocole MCP fournis par vBlogLib v0.10.1. Les jetons `lbp_` et les comptes existants sont conservés. À la mise à jour : créer `gitea.netrc` avant `docker compose build` (voir [Démarrage](#démarrage)), et chaque utilisateur se reconnecte une fois (cookies renommés). En OIDC avec `OIDC_ADMIN_GROUPS` ou `OIDC_ADMIN_EMAILS`, ces réglages décident seuls du rôle des comptes SSO, y compris pour le dernier administrateur. |
| [1.0.2](https://gitea.vlab.bzh/vLab-BZH/laboxpilot/releases/tag/v1.0.2) | 2026-12-15 | Correctif : `docker compose build` échouait en 1.0.1 (test lisant `images/`, absent du contexte de build). Version portée par le code (plus de « dev » dans « À propos »), nouvelle icône, logo et lien vBlog.io dans « À propos » ; fenêtre « Assistant » compactée sur une page (point d'entrée en double retiré, création du jeton sur une ligne). |
| [1.0.1](https://gitea.vlab.bzh/vLab-BZH/laboxpilot/releases/tag/v1.0.1) | 2026-12-15 | Première version officielle. Dockerfile équivalent par instance, en plus du compose (onglet « Dockerfile » de la fenêtre Compose, [guide](doc/fonctions.md#instances-et-interface)) ; révocation des jetons MCP dans la fenêtre « Assistant » de l'instance. |
| 1.0.0-beta | | Version bêta. |

La version affichée dans « À propos » est celle du code (`main.version`, tenue égale à la dernière ligne de ce tableau par un test) ; `LABOXPILOT_VERSION` dans le `.env` ne sert qu'à la forcer.

## Licence

Apache 2.0, voir [LICENSE](LICENSE) et [NOTICE](NOTICE). Parties adaptées d'Excalicloud et d'Upandown (MIT, vLab-BZH), voir [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
