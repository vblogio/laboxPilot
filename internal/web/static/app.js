"use strict";
/* Interface laBoxPilot : une page, du JavaScript sans dépendance, aucune chaîne HTML
   (tout passe par textContent), compatible avec la CSP « script-src 'self' ». */

const $app = document.getElementById("app");
let me = null; // réponse de /api/me
let timer = null; // rafraîchissement automatique de la vue courante
let cleanup = null; // libère la vue courante (WebSocket, terminal)

// --- Utilitaires ---------------------------------------------------------------------

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === false || v == null) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value") el.value = v;
    else if (v === true) el.setAttribute(k, "");
    else el.setAttribute(k, v);
  }
  for (const kid of kids.flat()) {
    if (kid == null || kid === false) continue;
    el.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

async function api(method, path, body) {
  const resp = await fetch(path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
    credentials: "same-origin",
  });
  let data = null;
  if (resp.status !== 204) {
    try { data = await resp.json(); } catch { /* corps vide */ }
  }
  if (resp.status === 401 && path !== "/api/me" && !path.startsWith("/auth/")) {
    me = null;
    render();
    throw new Error("session expirée");
  }
  if (!resp.ok) throw new Error((data && data.error) || `erreur ${resp.status}`);
  return data;
}

function toast(msg) {
  const t = h("div", { class: "toast" }, msg);
  document.body.append(t);
  setTimeout(() => t.remove(), 2600);
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast("Copié");
  } catch {
    toast("Copie impossible : sélectionner le texte à la main");
  }
}

function fmtDate(s) {
  if (!s) return "";
  const d = new Date(s);
  return isNaN(d) ? "" : d.toLocaleString("fr-FR", { dateStyle: "short", timeStyle: "medium" });
}
function ago(s) {
  if (!s) return "jamais";
  const sec = (Date.now() - new Date(s)) / 1000;
  if (sec < 90) return "à l'instant";
  if (sec < 5400) return `il y a ${Math.round(sec / 60)} min`;
  if (sec < 129600) return `il y a ${Math.round(sec / 3600)} h`;
  return fmtDate(s);
}

function modal(title, body, buttons) {
  const dlg = h("dialog", {});
  dlg.append(
    h("div", { class: "dh" }, h("h2", {}, title), h("button", { class: "small", onclick: () => dlg.close(), "aria-label": "Fermer" }, "✕")),
    h("div", { class: "db" }, body),
    h("div", { class: "df" }, buttons(dlg)));
  dlg.addEventListener("close", () => dlg.remove());
  document.body.append(dlg);
  dlg.showModal();
  return dlg;
}

function confirmBox(title, text, label, extra) {
  return new Promise((resolve) => {
    let ok = false;
    const dlg = modal(title, [h("p", {}, text), extra && extra.node], (d) => [
      h("button", { onclick: () => d.close() }, "Annuler"),
      h("button", { class: "danger", onclick: () => { ok = true; d.close(); } }, label),
    ]);
    dlg.addEventListener("close", () => resolve(ok));
  });
}

const THEME_KEY = "laboxpilot-theme";
function applyTheme() {
  const t = localStorage.getItem(THEME_KEY) || (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  document.documentElement.dataset.theme = t;
}
function toggleTheme() {
  localStorage.setItem(THEME_KEY, document.documentElement.dataset.theme === "dark" ? "light" : "dark");
  applyTheme();
}

function mcpURL(name) { return `${(me.publicUrl || location.origin).replace(/\/$/, "")}/mcp/${name}`; }
function mcpCommand(name, secret) {
  return `claude mcp add --transport http laboxpilot-${name} ${mcpURL(name)} --header "Authorization: Bearer ${secret}"`;
}

// --- Navigation ------------------------------------------------------------------------

const ROUTES = [
  { path: "/", label: "Instances", icon: "▣", view: viewInstances },
  { path: "/recordings", label: "Sessions", icon: "◉", view: viewRecordings },
  { path: "/tokens", label: "Jetons", icon: "⚿", view: viewTokens },
  { path: "/audit", label: "Journal", icon: "☰", view: viewAudit },
  { path: "/users", label: "Utilisateurs", icon: "☺", view: viewUsers, admin: true },
  { path: "/account", label: "Compte", icon: "⚙", view: viewAccount },
];

function go(path) {
  history.pushState({}, "", path);
  render();
}
window.addEventListener("popstate", render);

// Pages dynamiques : /console/<instance>, /recordings/<id>, /watch/<id>.
const DYNAMIC = [
  { prefix: "/console/", parent: "/", view: (m, a) => viewConsole(m, a) },
  { prefix: "/recordings/", parent: "/recordings", view: (m, a) => viewPlayer(m, a) },
  { prefix: "/watch/", parent: "/recordings", view: (m, a) => viewWatch(m, a) },
];

function currentRoute() {
  const d = DYNAMIC.find((x) => location.pathname.startsWith(x.prefix) && location.pathname.length > x.prefix.length);
  if (d) {
    const arg = decodeURIComponent(location.pathname.slice(d.prefix.length));
    const parent = ROUTES.find((x) => x.path === d.parent);
    return { ...parent, view: (m) => d.view(m, arg) };
  }
  const r = ROUTES.find((x) => x.path === location.pathname && (!x.admin || me.admin));
  return r || ROUTES[0];
}

async function loadMe() {
  me = await api("GET", "/api/me");
}

async function render() {
  clearInterval(timer);
  if (cleanup) { cleanup(); cleanup = null; }
  if (!me) {
    try { await loadMe(); } catch (e) { $app.replaceChildren(h("div", { class: "login" }, h("div", { class: "banner bad" }, e.message))); return; }
  }
  if (!me.user) { viewLogin(); return; }
  const route = currentRoute();
  const main = h("div", { class: "main" });
  const side = h("nav", { class: "sidebar" },
    h("div", { class: "brand" }, h("img", { src: "/favicon.svg", alt: "" }), "laBoxPilot"),
    ROUTES.filter((r) => !r.admin || me.admin).map((r) =>
      h("a", { class: "nav" + (r.path === route.path ? " active" : ""), href: r.path, onclick: (e) => { e.preventDefault(); go(r.path); } },
        h("span", {}, r.icon), r.label,
        r.path === "/users" && me.pending ? h("span", { class: "badge warn" }, me.pending) : null)),
    h("div", { class: "spacer" }),
    h("div", { class: "me" },
      h("div", { class: "name" }, me.user.name),
      h("div", { class: "muted" }, me.admin ? "administrateur" : "utilisateur"),
      h("div", { class: "row" },
        h("button", { class: "small", onclick: toggleTheme }, "Thème"),
        me.logout ? h("button", { class: "small", onclick: () => { location.href = me.logout; } }, "Déconnexion") : null),
      h("div", { class: "muted hint" }, "v" + me.version)));
  $app.replaceChildren(h("div", { class: "layout" }, side, main));
  try { await route.view(main); } catch (e) { main.replaceChildren(h("div", { class: "banner bad" }, e.message)); }
}

// --- Connexion ---------------------------------------------------------------------------

function viewLogin() {
  const err = h("div", { class: "err" });
  const user = h("input", { autocomplete: "username", required: true, autofocus: true });
  const pass = h("input", { type: "password", autocomplete: "current-password", required: true });
  const name = h("input", { autocomplete: "name" });
  let creating = me.setup;
  const canRegister = me.local && (me.setup || me.registration !== "closed");
  const title = h("h2", {});
  const nameBox = h("div", {}, h("label", {}, "Nom affiché"), name);
  const submit = h("button", { class: "primary", type: "submit" });
  const toggle = h("button", { type: "button", class: "link" });
  const intro = h("div", { class: "banner ok" });

  function sync() {
    title.textContent = creating ? (me.setup ? "Créer le compte administrateur" : "Créer un compte") : "Connexion";
    submit.textContent = creating ? "Créer le compte" : "Se connecter";
    nameBox.classList.toggle("hidden", !creating);
    pass.autocomplete = creating ? "new-password" : "current-password";
    toggle.textContent = creating ? "J'ai déjà un compte" : "Créer un compte";
    toggle.classList.toggle("hidden", !canRegister || me.setup);
    intro.classList.toggle("hidden", !me.setup);
    intro.textContent = "Première utilisation : ce compte sera l'administrateur.";
  }
  const form = h("form", { class: "card", onsubmit: async (e) => {
    e.preventDefault();
    err.textContent = "";
    try {
      if (creating) {
        const r = await api("POST", "/auth/local/register", { username: user.value, name: name.value || user.value, password: pass.value });
        if (r.status === "pending") { err.textContent = "Compte créé : en attente de validation par un administrateur."; return; }
      } else {
        await api("POST", "/auth/local/login", { username: user.value, password: pass.value });
      }
      me = null;
      render();
    } catch (ex) { err.textContent = ex.message; }
  } },
    title, intro,
    me.local ? [h("label", {}, "Identifiant"), user, nameBox, h("label", {}, "Mot de passe"), pass,
      me.setup || creating ? h("div", { class: "hint" }, "10 caractères minimum.") : null,
      h("div", { class: "err-wrap" }, err), h("div", {}, submit, " ", toggle)] : null,
    me.oidc ? h("a", { class: "btn sso", href: "/auth/login" }, `Se connecter avec ${me.oidcName || "SSO"}`) : null);
  toggle.addEventListener("click", () => { creating = !creating; sync(); });
  sync();
  $app.replaceChildren(h("div", { class: "login" }, h("div", { class: "brand" }, h("img", { src: "/favicon.svg", alt: "" }), "laBoxPilot"), form));
}

// --- Instances -----------------------------------------------------------------------------

async function viewInstances(main) {
  const list = h("div", { class: "grid" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Instances"), h("div", { class: "spacer" }),
    h("button", { class: "primary", onclick: () => createInstanceDialog(reload) }, "+ Nouvelle instance")), list);

  async function reload() {
    const items = await api("GET", "/api/instances");
    if (!items.length) {
      list.replaceChildren(h("div", { class: "card empty", style: null }, "Aucune instance. Créez-en une pour que Claude dispose d'un poste de travail isolé."));
      return;
    }
    list.replaceChildren(...items.map((i) => instanceCard(i, reload)));
  }
  await reload();
  timer = setInterval(() => reload().catch(() => {}), 8000);
}

function instanceCard(i, reload) {
  const act = (fn, msg) => async () => {
    try { await fn(); if (msg) toast(msg); } catch (e) { toast(e.message); }
    reload();
  };
  const running = i.status === "running";
  return h("div", { class: "card inst" },
    h("h3", {}, h("span", { class: "dot " + i.status }), i.name,
      h("span", { class: "badge " + (running ? "ok" : "warn") }, running ? "démarrée" : i.status === "exited" ? "arrêtée" : i.status)),
    i.description ? h("p", { class: "muted" }, i.description) : null,
    h("div", { class: "meta" }, h("span", {}, i.distro), h("span", {}, `${i.memoryMB} Mo`), h("span", {}, `${i.cpus} CPU`),
      h("span", {}, `${i.pids} proc.`), i.owner ? null : h("span", {}, "créée en CLI")),
    h("div", { class: "meta" }, i.tools.map((t) => h("span", { class: "badge acc" }, t))),
    h("div", { class: "actions" },
      h("button", { class: "primary small", onclick: () => connectDialog(i) }, "Connecter Claude"),
      me.console && running ? h("button", { class: "small", onclick: () => go(`/console/${i.name}`) }, "Console") : null,
      running ? h("button", { class: "small", onclick: act(() => api("POST", `/api/instances/${i.name}/stop`), "Instance arrêtée") }, "Arrêter")
        : h("button", { class: "small", onclick: act(() => api("POST", `/api/instances/${i.name}/start`), "Instance démarrée") }, "Démarrer"),
      h("button", { class: "small danger", onclick: async () => {
        const purge = h("input", { type: "checkbox" });
        const ok = await confirmBox(`Supprimer « ${i.name} » ?`, "Le conteneur et son réseau seront supprimés.", "Supprimer",
          { node: h("label", { class: "inline" }, purge, "Supprimer aussi les fichiers de /work (irréversible)") });
        if (ok) act(() => api("DELETE", `/api/instances/${i.name}${purge.checked ? "?purge=1" : ""}`), "Instance supprimée")();
      } }, "Supprimer")));
}

function createInstanceDialog(done) {
  const name = h("input", { placeholder: "dev", required: true, pattern: "[a-z][a-z0-9-]{0,30}" });
  const distro = h("select", {}, me.distros.map((d) => h("option", { value: d }, d)));
  const desc = h("input", { placeholder: "À quoi sert cette instance (facultatif)" });
  const mem = h("input", { type: "number", value: "2048", min: "256", step: "256" });
  const cpus = h("input", { type: "number", value: "2", min: "0.1", step: "0.5" });
  const pids = h("input", { type: "number", value: "512", min: "32", step: "32" });
  const tools = me.tools.map((t) => h("input", { type: "checkbox", value: t, checked: me.defaultTools.includes(t) }));
  const err = h("div", { class: "err" });
  const body = h("div", {},
    h("label", {}, "Nom"), name, h("div", { class: "hint" }, "Minuscules, chiffres et tirets."),
    h("label", {}, "Distribution"), distro,
    h("label", {}, "Description"), desc,
    h("div", { class: "row2" }, h("div", {}, h("label", {}, "Mémoire (Mo)"), mem), h("div", {}, h("label", {}, "CPU"), cpus), h("div", {}, h("label", {}, "Processus max"), pids)),
    h("label", {}, "Outils MCP activés"),
    h("div", { class: "checks" }, me.tools.map((t, k) => h("label", { class: "inline" }, tools[k], h("code", {}, t)))),
    h("div", { class: "hint" }, "Conteneur durci : sans privilèges, sans capacités, utilisateur non-root, fichiers dans /work."), err);
  modal("Nouvelle instance", body, (d) => {
    const go_ = h("button", { class: "primary", onclick: async () => {
      err.textContent = "";
      go_.disabled = true; go_.textContent = "Création…";
      try {
        await api("POST", "/api/instances", {
          name: name.value.trim(), distro: distro.value, description: desc.value,
          memoryMB: +mem.value, cpus: +cpus.value, pids: +pids.value,
          tools: tools.filter((c) => c.checked).map((c) => c.value),
        });
        d.close(); toast("Instance créée"); done();
      } catch (e) { err.textContent = e.message; go_.disabled = false; go_.textContent = "Créer"; }
    } }, "Créer");
    return [h("button", { onclick: () => d.close() }, "Annuler"), go_];
  });
}

function connectDialog(inst) {
  const out = h("div", {});
  const ttl = h("select", {}, [["24", "24 heures"], ["168", "7 jours"], ["720", "30 jours"], ["0", "Sans expiration"]].map(([v, l]) => h("option", { value: v }, l)));
  const name = h("input", { value: `claude-${inst.name}` });
  const err = h("div", { class: "err" });
  const body = h("div", {},
    h("p", {}, "Point d'entrée MCP de l'instance (Streamable HTTP) :"),
    cmdBox(mcpURL(inst.name)),
    h("p", { class: "muted" }, "Il faut un jeton limité à cette instance. Il n'est affiché qu'une fois."),
    h("label", {}, "Nom du jeton"), name, h("label", {}, "Durée de validité"), ttl, err, out);
  modal(`Connecter Claude à « ${inst.name} »`, body, (d) => {
    const mk = h("button", { class: "primary", onclick: async () => {
      err.textContent = "";
      try {
        const r = await api("POST", "/api/tokens", { name: name.value, instances: [inst.name], ttlHours: +ttl.value });
        mk.disabled = true;
        out.replaceChildren(secretBlock(inst.name, r.secret));
      } catch (e) { err.textContent = e.message; }
    } }, "Créer le jeton");
    return [h("button", { onclick: () => d.close() }, "Fermer"), mk];
  });
}

function cmdBox(text, cls) {
  return h("div", { class: "cmd " + (cls || "") }, text, h("button", { class: "small", onclick: () => copy(text) }, "Copier"));
}

function secretBlock(instance, secret) {
  return h("div", {},
    h("div", { class: "banner warn" }, "Copiez ce jeton maintenant : il ne sera plus jamais affiché."),
    h("label", {}, "Jeton"), cmdBox(secret, "secret"),
    instance ? [h("label", {}, "Commande Claude Code"), cmdBox(mcpCommand(instance, secret))] : null);
}

// --- Jetons -----------------------------------------------------------------------------------

async function viewTokens(main) {
  const body = h("div", { class: "card tablewrap" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Jetons d'accès MCP"), h("div", { class: "spacer" }),
    h("button", { class: "primary", onclick: () => createTokenDialog(reload) }, "+ Nouveau jeton")),
    h("p", { class: "muted" }, "Un jeton donne à un client MCP (Claude Code, Claude Desktop) l'accès à des instances précises. Il est stocké haché et ne peut pas gérer les jetons ni les comptes."),
    body);
  async function reload() {
    const items = await api("GET", "/api/tokens");
    if (!items.length) { body.replaceChildren(h("div", { class: "empty" }, "Aucun jeton.")); return; }
    body.replaceChildren(h("table", {},
      h("thead", {}, h("tr", {}, ["Nom", "Instances", "Créé par", "Expire", "Dernier usage", ""].map((x) => h("th", {}, x)))),
      h("tbody", {}, items.map((t) => h("tr", {},
        h("td", {}, h("strong", {}, t.name)),
        h("td", {}, t.scope.map((s) => h("span", { class: "badge acc" }, s === "*" ? "toutes" : s), " ")),
        h("td", {}, t.ownerName || ""),
        h("td", {}, t.expires ? (new Date(t.expires) < new Date() ? h("span", { class: "badge bad" }, "expiré") : fmtDate(t.expires)) : "jamais"),
        h("td", {}, ago(t.lastUsed)),
        h("td", {}, h("button", { class: "small danger", onclick: async () => {
          if (await confirmBox("Révoquer ce jeton ?", `« ${t.name} » cessera immédiatement de fonctionner.`, "Révoquer")) {
            try { await api("DELETE", `/api/tokens/${t.id}`); toast("Jeton révoqué"); } catch (e) { toast(e.message); }
            reload();
          }
        } }, "Révoquer")))))));
  }
  await reload();
}

async function createTokenDialog(done) {
  const insts = await api("GET", "/api/instances");
  const name = h("input", { placeholder: "claude-desktop", required: true });
  const ttl = h("select", {}, [["24", "24 heures"], ["168", "7 jours"], ["720", "30 jours"], ["8760", "1 an"], ["0", "Sans expiration"]].map(([v, l]) => h("option", { value: v, selected: v === "720" }, l)));
  const boxes = insts.map((i) => h("input", { type: "checkbox", value: i.name }));
  const all = me.admin ? h("input", { type: "checkbox", value: "*" }) : null;
  const err = h("div", { class: "err" }), out = h("div", {});
  const body = h("div", {}, h("label", {}, "Nom"), name,
    h("label", {}, "Instances autorisées"),
    h("div", { class: "checks" }, insts.length ? insts.map((i, k) => h("label", { class: "inline" }, boxes[k], i.name)) : h("span", { class: "muted" }, "Aucune instance : en créer d'abord."),
      all ? h("label", { class: "inline" }, all, h("em", {}, "toutes (administrateur)")) : null),
    h("label", {}, "Durée de validité"), ttl, err, out);
  modal("Nouveau jeton", body, (d) => {
    const mk = h("button", { class: "primary", onclick: async () => {
      err.textContent = "";
      const scope = all && all.checked ? ["*"] : boxes.filter((b) => b.checked).map((b) => b.value);
      try {
        const r = await api("POST", "/api/tokens", { name: name.value, instances: scope, ttlHours: +ttl.value });
        mk.disabled = true;
        out.replaceChildren(secretBlock(scope.length === 1 && scope[0] !== "*" ? scope[0] : null, r.secret));
        done();
      } catch (e) { err.textContent = e.message; }
    } }, "Créer");
    return [h("button", { onclick: () => d.close() }, "Fermer"), mk];
  });
}

// --- Journal d'audit -----------------------------------------------------------------------------

const TOOL_LABEL = {
  "ui:instance.create": "création d'instance", "ui:instance.start": "démarrage", "ui:instance.stop": "arrêt",
  "ui:instance.remove": "suppression d'instance", "ui:token.create": "création de jeton", "ui:token.revoke": "révocation de jeton",
  "ui:user.create": "création de compte", "ui:user.update": "modification de compte", "ui:user.delete": "suppression de compte",
};

async function viewAudit(main) {
  const body = h("div", { class: "card tablewrap" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Journal d'audit"), h("div", { class: "spacer" }),
    h("button", { onclick: () => reload() }, "Rafraîchir")),
    h("p", { class: "muted" }, "Actions de l'interface et appels MCP de Claude, du plus récent au plus ancien. Le contenu des fichiers n'est jamais conservé."), body);
  async function reload() {
    const items = await api("GET", "/api/audit?n=200");
    if (!items.length) { body.replaceChildren(h("div", { class: "empty" }, "Rien pour l'instant.")); return; }
    body.replaceChildren(h("table", {},
      h("thead", {}, h("tr", {}, ["Date", "Origine", "Instance", "Action", "Résultat", "Détail"].map((x) => h("th", {}, x)))),
      h("tbody", {}, items.map((e) => h("tr", {},
        h("td", {}, fmtDate(e.time)),
        h("td", {}, e.user ? `${e.user} (interface)` : e.tokenName ? `jeton ${e.tokenName}` : "?"),
        h("td", {}, e.instance || "-"),
        h("td", {}, TOOL_LABEL[e.tool] || e.tool),
        h("td", {}, e.ok ? h("span", { class: "badge ok" }, e.exitCode != null && e.exitCode !== 0 ? `sortie ${e.exitCode}` : "ok") : h("span", { class: "badge bad" }, "erreur")),
        h("td", { class: "args" }, e.error || (e.args ? JSON.stringify(e.args) : "")))))));
  }
  await reload();
  timer = setInterval(() => reload().catch(() => {}), 10000);
}

// --- Utilisateurs (administrateur) -----------------------------------------------------------------

async function viewUsers(main) {
  const body = h("div", { class: "card tablewrap" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Utilisateurs"), h("div", { class: "spacer" }),
    h("button", { class: "primary", onclick: () => createUserDialog(reload) }, "+ Nouveau compte")), body);
  async function reload() {
    const users = await api("GET", "/api/admin/users");
    body.replaceChildren(h("table", {},
      h("thead", {}, h("tr", {}, ["Compte", "Origine", "Rôle", "État", "Dernière connexion", ""].map((x) => h("th", {}, x)))),
      h("tbody", {}, users.map((u) => {
        const self = u.id === me.user.id;
        const patch = async (p) => { try { await api("PATCH", `/api/admin/users/${u.id}`, p); await loadMe(); } catch (e) { toast(e.message); } render(); };
        const role = h("select", { disabled: self, onchange: () => patch({ role: role.value }) },
          ["admin", "user"].map((r) => h("option", { value: r, selected: r === u.role }, r === "admin" ? "administrateur" : "utilisateur")));
        return h("tr", {},
          h("td", {}, h("strong", {}, u.name), h("div", { class: "muted" }, u.username || u.email || u.id)),
          h("td", {}, u.provider === "oidc" ? "SSO" : "local"),
          h("td", {}, role),
          h("td", {}, h("span", { class: "badge " + (u.status === "active" ? "ok" : u.status === "pending" ? "warn" : "bad") },
            { active: "actif", pending: "à valider", disabled: "désactivé" }[u.status] || u.status)),
          h("td", {}, ago(u.lastLogin)),
          h("td", {},
            u.status === "pending" ? h("button", { class: "small primary", onclick: () => patch({ status: "active" }) }, "Valider") : null, " ",
            !self && u.status === "active" ? h("button", { class: "small", onclick: () => patch({ status: "disabled" }) }, "Désactiver") : null,
            !self && u.status === "disabled" ? h("button", { class: "small", onclick: () => patch({ status: "active" }) }, "Réactiver") : null, " ",
            !self ? h("button", { class: "small danger", onclick: async () => {
              if (await confirmBox("Supprimer ce compte ?", `« ${u.name} » et tous ses jetons seront supprimés. Ses instances restent (visibles des administrateurs).`, "Supprimer")) {
                try { await api("DELETE", `/api/admin/users/${u.id}`); } catch (e) { toast(e.message); }
                reload();
              }
            } }, "Supprimer") : null));
      }))));
  }
  await reload();
}

function createUserDialog(done) {
  const user = h("input", { required: true, autocomplete: "off" }), name = h("input", {});
  const pass = h("input", { type: "password", autocomplete: "new-password" });
  const role = h("select", {}, h("option", { value: "user" }, "utilisateur"), h("option", { value: "admin" }, "administrateur"));
  const err = h("div", { class: "err" });
  modal("Nouveau compte local", h("div", {}, h("label", {}, "Identifiant"), user, h("label", {}, "Nom affiché"), name,
    h("label", {}, "Mot de passe"), pass, h("div", { class: "hint" }, "10 caractères minimum."), h("label", {}, "Rôle"), role, err),
  (d) => [h("button", { onclick: () => d.close() }, "Annuler"), h("button", { class: "primary", onclick: async () => {
    try {
      await api("POST", "/api/admin/users", { username: user.value, name: name.value || user.value, password: pass.value, role: role.value });
      d.close(); toast("Compte créé"); done();
    } catch (e) { err.textContent = e.message; }
  } }, "Créer")]);
}

// --- Compte -----------------------------------------------------------------------------------------

async function viewAccount(main) {
  main.append(h("div", { class: "head" }, h("h1", {}, "Compte")),
    h("div", { class: "card" }, h("h2", {}, me.user.name),
      h("p", { class: "muted" }, [me.user.email, me.user.provider === "oidc" ? "connecté par SSO" : "compte local", me.admin ? "administrateur" : "utilisateur"].filter(Boolean).join(" · "))));
  if (!me.canChangePassword) return;
  const cur = h("input", { type: "password", autocomplete: "current-password" });
  const nw = h("input", { type: "password", autocomplete: "new-password" });
  const err = h("div", { class: "err" });
  main.append(h("form", { class: "card", onsubmit: async (e) => {
    e.preventDefault(); err.textContent = "";
    try { await api("POST", "/api/account/password", { current: cur.value, new: nw.value }); cur.value = nw.value = ""; toast("Mot de passe modifié"); }
    catch (ex) { err.textContent = ex.message; }
  } }, h("h2", {}, "Changer le mot de passe"), h("label", {}, "Mot de passe actuel"), cur,
    h("label", {}, "Nouveau mot de passe"), nw, h("div", { class: "hint" }, "10 caractères minimum."), err,
    h("div", {}, h("button", { class: "primary", type: "submit" }, "Modifier"))));
}

// --- Terminal : chargement d'xterm.js, console, sessions, lecteur, supervision ------------------

let xtermReady = null;
function loadXterm() {
  if (xtermReady) return xtermReady;
  const script = (src) => new Promise((ok, ko) => {
    const s = document.createElement("script");
    s.src = src; s.onload = ok; s.onerror = () => ko(new Error("chargement impossible : " + src));
    document.head.append(s);
  });
  document.head.append(h("link", { rel: "stylesheet", href: "/vendor/xterm.css" }));
  xtermReady = script("/vendor/xterm.js").then(() => script("/vendor/addon-fit.js"));
  return xtermReady;
}

function newTerm(opts) {
  const term = new Terminal({
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace', fontSize: 14,
    scrollback: 5000, allowProposedApi: false,
    theme: { background: "#0f1218", foreground: "#e6e9f2", cursor: "#6e9bff", selectionBackground: "#33447a" },
    ...opts,
  });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  return { term, fit };
}

function wsURL(path) { return `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}${path}`; }
const utf8 = new TextEncoder();

function termPage(main, title, ...tools) {
  main.classList.add("termpage");
  const box = h("div", { class: "termbox" });
  main.append(h("div", { class: "head" }, h("h1", {}, title), h("div", { class: "spacer" }), ...tools), box);
  return box;
}

async function viewConsole(main, name) {
  await loadXterm();
  const status = h("span", { class: "badge warn" }, "connexion…");
  const rec = h("a", { class: "btn small hidden", href: "/recordings" }, "Voir l'enregistrement");
  const box = termPage(main, `Console : ${name}`, status, rec,
    h("button", { class: "small", onclick: () => go("/") }, "Retour aux instances"));
  const { term, fit } = newTerm({ cursorBlink: true });
  term.open(box);
  fit.fit();
  const ws = new WebSocket(wsURL(`/api/instances/${encodeURIComponent(name)}/console?cols=${term.cols}&rows=${term.rows}`));
  ws.binaryType = "arraybuffer";
  let opened = false;
  ws.onopen = () => { opened = true; status.className = "badge ok"; status.textContent = "connectée, enregistrée"; term.focus(); };
  ws.onmessage = (e) => term.write(new Uint8Array(e.data));
  ws.onclose = () => {
    status.className = "badge bad";
    status.textContent = opened ? "session terminée" : "connexion refusée";
    rec.classList.toggle("hidden", !opened);
    term.write(opened ? "\r\n\x1b[2m[session terminée, voir Sessions]\x1b[0m\r\n"
      : "\r\n\x1b[31mConnexion impossible : l'instance est-elle démarrée, et avez-vous le droit d'y accéder ?\x1b[0m\r\n");
  };
  term.onData((d) => { if (ws.readyState === 1) ws.send(utf8.encode(d)); });
  term.onResize(({ cols, rows }) => { if (ws.readyState === 1) ws.send(JSON.stringify({ type: "resize", cols, rows })); });
  const ro = new ResizeObserver(() => fit.fit());
  ro.observe(box);
  cleanup = () => { ro.disconnect(); ws.onclose = null; ws.close(); term.dispose(); };
}

// Supervision en direct, en lecture seule.
async function viewWatch(main, id) {
  await loadXterm();
  const status = h("span", { class: "badge warn" }, "connexion…");
  const box = termPage(main, "Supervision en direct", status,
    h("button", { class: "small danger", onclick: async () => {
      if (await confirmBox("Terminer cette session ?", "Le shell de l'utilisateur sera fermé immédiatement.", "Terminer")) {
        try { await api("DELETE", `/api/console/sessions/${id}`); toast("Session terminée"); } catch (e) { toast(e.message); }
      }
    } }, "Terminer la session"),
    h("button", { class: "small", onclick: () => go("/recordings") }, "Retour"));
  const { term, fit } = newTerm({ disableStdin: true, cursorBlink: false });
  term.open(box);
  fit.fit();
  const ws = new WebSocket(wsURL(`/api/console/sessions/${encodeURIComponent(id)}/watch`));
  ws.binaryType = "arraybuffer";
  let opened = false;
  ws.onopen = () => { opened = true; status.className = "badge ok"; status.textContent = "en direct (lecture seule)"; };
  ws.onmessage = (e) => term.write(new Uint8Array(e.data));
  ws.onclose = () => { status.className = "badge bad"; status.textContent = opened ? "session terminée" : "session introuvable"; };
  const ro = new ResizeObserver(() => fit.fit());
  ro.observe(box);
  cleanup = () => { ro.disconnect(); ws.onclose = null; ws.close(); term.dispose(); };
}

function fmtDur(sec) {
  sec = Math.round(sec);
  const m = Math.floor(sec / 60), s = sec % 60;
  return m >= 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : m ? `${m} min ${s} s` : `${s} s`;
}
function fmtSize(n) { return n > 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} Mo` : `${Math.max(1, Math.round(n / 1024))} Ko`; }

async function viewRecordings(main) {
  const live = h("div", { class: "card tablewrap hidden" });
  const body = h("div", { class: "card tablewrap" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Sessions de console")),
    h("p", { class: "muted" }, "Chaque console ouverte dans l'interface est enregistrée (sortie du terminal) et rejouable. Un enregistrement peut contenir des secrets affichés à l'écran : ne le partagez pas."),
    live, body);

  async function reload() {
    const [sessions, recs] = await Promise.all([api("GET", "/api/console/sessions"), api("GET", "/api/recordings")]);
    live.classList.toggle("hidden", !sessions.length);
    if (sessions.length) {
      live.replaceChildren(h("h2", {}, "En cours"), h("table", {},
        h("thead", {}, h("tr", {}, ["Instance", "Utilisateur", "Depuis", "Superviseurs", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, sessions.map((s) => h("tr", {},
          h("td", {}, h("strong", {}, s.instance)), h("td", {}, s.userName || s.user), h("td", {}, ago(s.start)), h("td", {}, s.watchers),
          h("td", {},
            me.admin ? h("button", { class: "small primary", onclick: () => go(`/watch/${s.id}`) }, "Superviser") : null, " ",
            h("button", { class: "small danger", onclick: async () => {
              if (await confirmBox("Terminer cette session ?", `La console de « ${s.userName || s.user} » sur ${s.instance} sera fermée.`, "Terminer")) {
                try { await api("DELETE", `/api/console/sessions/${s.id}`); } catch (e) { toast(e.message); }
                reload();
              }
            } }, "Terminer")))))));
    }
    if (!recs.length) { body.replaceChildren(h("div", { class: "empty" }, "Aucune session enregistrée. Ouvrez la console d'une instance démarrée.")); return; }
    body.replaceChildren(h("table", {},
      h("thead", {}, h("tr", {}, ["Date", "Instance", "Utilisateur", "Durée", "État", "Taille", ""].map((x) => h("th", {}, x)))),
      h("tbody", {}, recs.map((r) => {
        const dur = r.end ? (new Date(r.end) - new Date(r.start)) / 1000 : null;
        return h("tr", {},
          h("td", {}, fmtDate(r.start)), h("td", {}, h("strong", {}, r.instance)), h("td", {}, r.user),
          h("td", {}, dur == null ? "-" : fmtDur(dur)),
          h("td", {}, h("span", { class: "badge " + (r.state === "done" ? "ok" : r.state === "running" ? "acc" : "warn") },
            { done: "terminée", running: "en cours", interrupted: "interrompue" }[r.state] || r.state),
            r.truncated ? h("span", { class: "badge warn" }, "tronquée") : null, r.inputRecorded ? h("span", { class: "badge bad" }, "saisie") : null),
          h("td", {}, fmtSize(r.bytes)),
          h("td", {},
            h("button", { class: "small primary", onclick: () => go(`/recordings/${r.id}`) }, "Rejouer"), " ",
            h("a", { class: "btn small", href: `/api/recordings/${r.id}/cast?download=1` }, "Télécharger"), " ",
            me.admin && r.state !== "running" ? h("button", { class: "small danger", onclick: async () => {
              if (await confirmBox("Supprimer cet enregistrement ?", "Irréversible.", "Supprimer")) {
                try { await api("DELETE", `/api/recordings/${r.id}`); } catch (e) { toast(e.message); }
                reload();
              }
            } }, "Supprimer") : null));
      }))));
  }
  await reload();
  timer = setInterval(() => reload().catch(() => {}), 5000);
}

// Lecteur : rejoue un .cast dans xterm.js, avec pause, vitesse et barre de position.
async function viewPlayer(main, id) {
  await loadXterm();
  const [meta, text, check] = await Promise.all([
    api("GET", `/api/recordings/${id}`),
    fetch(`/api/recordings/${id}/cast`, { credentials: "same-origin" }).then((r) => { if (!r.ok) throw new Error("lecture impossible"); return r.text(); }),
    api("GET", `/api/recordings/${id}/verify`).catch(() => ({ ok: false })),
  ]);
  const lines = text.split("\n").filter(Boolean);
  const header = JSON.parse(lines[0]);
  const events = lines.slice(1).map((l) => JSON.parse(l)).filter((e) => e[1] === "o" || e[1] === "r");
  // Les silences de plus de 2 s sont raccourcis, comme dans asciinema.
  const eff = [];
  let prev = 0, acc = 0;
  for (const e of events) { acc += Math.min(e[0] - prev, 2); prev = e[0]; eff.push(acc); }
  const total = acc;

  const slider = h("input", { type: "range", min: "0", max: String(Math.max(1, Math.round(total * 1000))), value: "0" });
  const clock = h("span", { class: "mono" }, "0:00");
  const playBtn = h("button", { class: "primary small" }, "Lecture");
  const speed = h("select", { class: "small" }, [1, 2, 4, 8].map((v) => h("option", { value: v }, `×${v}`)));
  const box = termPage(main, `${meta.instance} : ${fmtDate(meta.start)}`,
    h("span", { class: "badge " + (check.ok ? "ok" : "bad") }, check.ok ? "intégrité vérifiée" : "intégrité NON vérifiée"),
    h("span", { class: "badge" }, `${meta.userName || meta.user} · ${fmtSize(meta.bytes)}`),
    h("button", { class: "small", onclick: () => go("/recordings") }, "Retour"));
  box.classList.add("player");
  main.append(h("div", { class: "controls card" }, playBtn, speed, slider, clock));

  const { term } = newTerm({ cols: header.width || 100, rows: header.height || 30, disableStdin: true, cursorBlink: false });
  term.open(box);

  let pos = 0, cur = 0, playing = false, tm = null;
  const fmtClock = (t) => `${Math.floor(t / 60)}:${String(Math.floor(t % 60)).padStart(2, "0")}`;
  const apply = (e) => {
    if (e[1] === "o") term.write(e[2]);
    else { const m = /^(\d+)x(\d+)$/.exec(e[2]); if (m) term.resize(+m[1], +m[2]); }
  };
  const show = () => { slider.value = String(Math.round(cur * 1000)); clock.textContent = `${fmtClock(cur)} / ${fmtClock(total)}`; };
  function pause() { playing = false; clearTimeout(tm); playBtn.textContent = pos >= events.length ? "Rejouer" : "Lecture"; }
  function step() {
    if (!playing) return;
    if (pos >= events.length) { cur = total; show(); pause(); return; }
    const wait = Math.max(0, (eff[pos] - cur) * 1000 / +speed.value);
    tm = setTimeout(() => { apply(events[pos]); cur = eff[pos]; pos++; show(); step(); }, wait);
  }
  function seek(t) {
    clearTimeout(tm);
    term.reset();
    term.resize(header.width || 100, header.height || 30);
    pos = 0;
    let out = "";
    while (pos < events.length && eff[pos] <= t) {
      if (events[pos][1] === "o") out += events[pos][2]; else { term.write(out); out = ""; apply(events[pos]); }
      pos++;
    }
    term.write(out);
    cur = t;
    show();
    if (playing) step();
  }
  playBtn.onclick = () => {
    if (playing) { pause(); return; }
    if (pos >= events.length) seek(0);
    playing = true; playBtn.textContent = "Pause"; step();
  };
  slider.oninput = () => seek(+slider.value / 1000);
  show();
  playing = true; playBtn.textContent = "Pause"; step();
  cleanup = () => { clearTimeout(tm); term.dispose(); };
}

applyTheme();
render();
