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
  for (const kid of kids.flat(Infinity)) {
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

// Icônes de la barre du haut, reprises d'upandown (frontend/src/icons.tsx) : tracés Papicons 0.2.3
// (MIT, Association Papillon) pour menu, paramètres, lune et déconnexion ; soleil dessiné dans le
// même esprit. Couleur héritée (currentColor).
const ICONS = {
  menu: {"k": "fill", "els": [["path", {"d": "M12 17c2.472 0 3.263.043 4.429.085 1.114.04 2.571.3 2.571 1.415s-1.457 1.375-2.571 1.415C15.263 19.957 14.472 20 12 20s-3.263-.043-4.429-.085C6.457 19.875 5 19.615 5 18.5s1.457-1.375 2.571-1.415C8.737 17.043 9.528 17 12 17M12 11c2.472 0 2.263.043 3.429.085 1.114.04 2.571.3 2.571 1.415s-1.457 1.375-2.571 1.415c-1.166.042-.957.085-3.429.085s-2.263-.043-3.429-.085C7.457 13.875 6 13.615 6 12.5s1.457-1.375 2.571-1.415C9.737 11.043 9.528 11 12 11M12 5c2.472 0 4.263.043 5.429.085 1.114.04 2.571.3 2.571 1.415s-1.457 1.375-2.571 1.415A152 152 0 0 1 12 8c-2.472 0-4.263-.043-5.429-.085C5.457 7.875 4 7.615 4 6.5s1.457-1.375 2.571-1.415C7.737 5.043 9.528 5 12 5"}]]},
  settings: {"k": "fill", "els": [["path", {"d": "M12 3c.593 0 1.309.202 1.892.412.66.238.99.948.822 1.63l-.183.746c-.098.4.114.809.47 1.016.357.207.814.184 1.112-.102l.555-.531c.508-.486 1.287-.557 1.824-.104.473.4 1.006.92 1.302 1.433.297.514.48 1.235.59 1.845.124.69-.328 1.33-1.002 1.527l-.739.215c-.396.115-.643.5-.643.913 0 .412.246.797.642.913l.741.216c.674.197 1.125.835 1 1.526-.11.61-.292 1.331-.589 1.845-.296.514-.829 1.032-1.302 1.433-.537.453-1.316.383-1.824-.103l-.555-.532c-.298-.286-.754-.31-1.112-.103-.356.207-.569.616-.47 1.016l.183.747c.167.682-.161 1.393-.822 1.63-.583.21-1.3.412-1.892.412-.594 0-1.309-.201-1.892-.411-.66-.238-.99-.949-.822-1.631l.182-.748c.098-.4-.114-.809-.47-1.015-.358-.206-.814-.183-1.112.103l-.554.532c-.508.486-1.288.556-1.824.103-.473-.4-1.006-.92-1.302-1.433-.297-.514-.48-1.235-.59-1.845-.125-.69.327-1.33 1-1.526l.74-.216c.396-.115.644-.5.644-.913 0-.412-.248-.798-.644-.913l-.74-.215c-.673-.196-1.124-.836-1-1.527.11-.61.293-1.331.59-1.845.296-.514.829-1.032 1.302-1.433.537-.453 1.316-.382 1.824.104l.554.531c.298.285.754.309 1.112.102.356-.207.568-.615.47-1.016l-.182-.746c-.167-.682.161-1.392.822-1.63.583-.21 1.298-.412 1.891-.412m0 6a3 3 0 1 0 0 6 3 3 0 0 0 0-6", "fill-rule": "evenodd", "clip-rule": "evenodd"}]]},
  moon: {"k": "fill", "els": [["path", {"d": "M11 3.857c.79 0 1 1.185.464 1.764a5.5 5.5 0 0 0 7.77 7.772c.58-.536 1.766-.325 1.766.464.003 4.97-4.03 8-9 8a9 9 0 0 1-9-9c0-4.97 3.03-9 8-9"}]]},
  logout: {"k": "fill", "els": [["path", {"d": "M7.5 3c1.272 0 2.281.143 3.045.321 1.234.288 2.004 1.367 2.15 2.626q.069.582.131 1.346c.065.811-.634 1.47-1.443 1.38L11 8.634c-.884-.098-1.732.167-2.357.794-.626.623-.976 1.557-.976 2.539s.35 1.916.976 2.539c.625.626 1.473.891 2.357.794l.382-.041c.81-.089 1.512.568 1.448 1.382a38 38 0 0 1-.136 1.413c-.146 1.259-.916 2.338-2.15 2.626C9.78 20.857 8.772 21 7.5 21s-2.282-.143-3.045-.321c-1.234-.288-2.004-1.367-2.15-2.626C2.152 16.74 2 14.743 2 12s.152-4.74.305-6.053c.146-1.259.916-2.338 2.15-2.626C5.218 3.143 6.228 3 7.5 3m8.396 4.384a1 1 0 0 1 1.414 0l3.773 3.773a1 1 0 0 1 0 1.414l-3.773 3.773a1 1 0 0 1-1.414-1.414L17.824 13l-6.442.281L11 13.3a1.25 1.25 0 0 1-.943-.361c-.25-.25-.39-.603-.39-.972 0-.37.14-.722.39-.972s.59-.377.943-.361l.382.016 6.655.29-2.141-2.141a1 1 0 0 1 0-1.414"}]]},
  // Onglets de la configuration d'instance : tracés au trait, dessinés pour laBoxPilot.
  info: {"k": "line", "els": [["circle", {"cx": "12", "cy": "12", "r": "8.5"}], ["path", {"d": "M12 11v5.5M12 7.6v.1"}]]},
  chip: {"k": "line", "els": [["rect", {"x": "6.5", "y": "6.5", "width": "11", "height": "11", "rx": "2"}], ["path", {"d": "M9.5 3v3.5M14.5 3v3.5M9.5 17.5V21M14.5 17.5V21M3 9.5h3.5M3 14.5h3.5M17.5 9.5H21M17.5 14.5H21"}]]},
  ram: {"k": "line", "els": [["rect", {"x": "2.5", "y": "5.5", "width": "19", "height": "10", "rx": "1.5"}], ["path", {"d": "M6.5 9v3M10 9v3M14 9v3M17.5 9v3M5 15.5v3M8.5 15.5v3M12 15.5v3M15.5 15.5v3M19 15.5v3"}]]},
  disk: {"k": "line", "els": [["ellipse", {"cx": "12", "cy": "6", "rx": "7.5", "ry": "2.8"}], ["path", {"d": "M4.5 6v12c0 1.55 3.36 2.8 7.5 2.8s7.5-1.25 7.5-2.8V6M4.5 12c0 1.55 3.36 2.8 7.5 2.8s7.5-1.25 7.5-2.8"}]]},
  plug: {"k": "line", "els": [["path", {"d": "M9 3v4.5M15 3v4.5M6.5 7.5h11v3a5.5 5.5 0 0 1-11 0zM12 16v5"}]]},
  network: {"k": "line", "els": [["rect", {"x": "9", "y": "3", "width": "6", "height": "5", "rx": "1.2"}], ["rect", {"x": "3", "y": "16", "width": "6", "height": "5", "rx": "1.2"}], ["rect", {"x": "15", "y": "16", "width": "6", "height": "5", "rx": "1.2"}], ["path", {"d": "M12 8v4M6 16v-4h12v4"}]]},
  user: {"k": "line", "els": [["circle", {"cx": "12", "cy": "8", "r": "4"}], ["path", {"d": "M4.5 20.5c.8-3.7 3.9-6 7.5-6s6.7 2.3 7.5 6"}]]},
  users: {"k": "line", "els": [["circle", {"cx": "9", "cy": "8.5", "r": "3.5"}], ["path", {"d": "M2.5 20c.7-3.3 3.3-5.3 6.5-5.3s5.8 2 6.5 5.3M15.5 5.2a3.5 3.5 0 0 1 0 6.6M18 14.9c1.9.7 3.2 2.5 3.6 5.1"}]]},
  key: {"k": "line", "els": [["circle", {"cx": "8", "cy": "15", "r": "4.5"}], ["path", {"d": "m11.2 11.8 8.3-8.3M16.5 6.5l2.5 2.5M14.5 8.5l2 2"}]]},
  trash: {"k": "line", "els": [["path", {"d": "M4.5 6.5h15M9.5 6.5V4.5h5v2M6.5 6.5l.9 12.2c.1 1 .9 1.8 1.9 1.8h5.4c1 0 1.8-.8 1.9-1.8l.9-12.2M10 10.5v6M14 10.5v6"}]]},
  camera: {"k": "line", "els": [["path", {"d": "M4 8.5c0-1.1.9-2 2-2h2l1.5-2.5h5L16 6.5h2c1.1 0 2 .9 2 2V18c0 1.1-.9 2-2 2H6c-1.1 0-2-.9-2-2z"}], ["circle", {"cx": "12", "cy": "13", "r": "3.5"}]]},
  route: {"k": "line", "els": [["path", {"d": "M4 8h15m-3.5-3.5L19 8l-3.5 3.5"}], ["path", {"d": "M20 16H5m3.5-3.5L5 16l3.5 3.5"}]]},
  globe: {"k": "line", "els": [["circle", {"cx": "12", "cy": "12", "r": "8.5"}], ["path", {"d": "M3.5 12h17M12 3.5c2.4 2.3 3.6 5.1 3.6 8.5s-1.2 6.2-3.6 8.5c-2.4-2.3-3.6-5.1-3.6-8.5s1.2-6.2 3.6-8.5z"}]]},
  // Boutons des cartes qui ouvrent une fenêtre : configuration (réglages), compose (fichier), assistant.
  sliders: {"k": "line", "els": [["path", {"d": "M4 7h8.5M17.5 7H20M4 17h2.5M11.5 17H20"}], ["circle", {"cx": "15", "cy": "7", "r": "2.5"}], ["circle", {"cx": "9", "cy": "17", "r": "2.5"}]]},
  filecode: {"k": "line", "els": [["path", {"d": "M6.5 3.5h7.5l4.5 4.5v11a1.5 1.5 0 0 1-1.5 1.5h-10.5a1.5 1.5 0 0 1-1.5-1.5V5a1.5 1.5 0 0 1 1.5-1.5z"}], ["path", {"d": "m10 11.5-2 2 2 2M14 11.5l2 2-2 2"}]]},
  bot: {"k": "line", "els": [["rect", {"x": "4.5", "y": "8", "width": "15", "height": "11", "rx": "3"}], ["path", {"d": "M12 4.5V8M9.5 12.5v2M14.5 12.5v2M2.5 12.5v2.5M21.5 12.5v2.5"}]]},
  power: {"k": "line", "els": [["path", {"d": "M12 3.5v8"}], ["path", {"d": "M7.2 6.6a7.5 7.5 0 1 0 9.6 0"}]]},
  layers: {"k": "line", "els": [["path", {"d": "m12 3.5 8.5 4.5-8.5 4.5-8.5-4.5z"}], ["path", {"d": "m3.5 12 8.5 4.5 8.5-4.5M3.5 16l8.5 4.5 8.5-4.5"}]]},
  shield: {"k": "line", "els": [["path", {"d": "M12 3 5 5.8v5.4c0 4.3 2.9 8 7 9.8 4.1-1.8 7-5.5 7-9.8V5.8z"}], ["path", {"d": "m9 12 2.2 2.2L15.5 10"}]]},
  // Menu latéral : une icône par vue, au trait comme les onglets de configuration.
  box: {"k": "line", "els": [["path", {"d": "M12 3 20 7.5v9L12 21l-8-4.5v-9z"}], ["path", {"d": "m4 7.5 8 4.5 8-4.5M12 12v9"}]]},
  topology: {"k": "line", "els": [["circle", {"cx": "12", "cy": "5.5", "r": "2.5"}], ["circle", {"cx": "5", "cy": "18", "r": "2.5"}], ["circle", {"cx": "19", "cy": "18", "r": "2.5"}], ["path", {"d": "M10.8 7.7 6.2 15.8M13.2 7.7l4.6 8.1M7.5 18h9"}]]},
  history: {"k": "line", "els": [["path", {"d": "M4.2 13.5A8 8 0 1 0 6 6.3"}], ["path", {"d": "M4.5 3.5v4h4M12 8v4.3l3 1.9"}]]},
  terminal: {"k": "line", "els": [["rect", {"x": "3", "y": "4.5", "width": "18", "height": "15", "rx": "2"}], ["path", {"d": "m7 9.5 3 2.5-3 2.5M12.5 15H17"}]]},
  journal: {"k": "line", "els": [["path", {"d": "M9 6.5h11M9 12h11M9 17.5h11M4.2 6.5h.1M4.2 12h.1M4.2 17.5h.1"}]]},
  // Punaise des panneaux latéraux épinglables (menu principal, panneau Réseaux de la Topologie) :
  // droite = épinglé, inclinée à 45° = désépinglé (repli automatique), même dessin partout.
  pin: {"k": "line", "els": [["path", {"d": "M9 3.5h6M10 3.5v5.2l-3.5 3.8v1.8h11v-1.8L14 8.7V3.5M12 14.3v6.2"}]]},
  sun: {"k": "fill", "els": [["circle", {"cx": "12", "cy": "12", "r": "4.5"}], ["path", {"d": "M12 2.5v1.5M12 20v1.5M2.5 12H4M20 12h1.5M5.3 5.3l1.05 1.05M17.65 17.65l1.05 1.05M5.3 18.7l1.05-1.05M17.65 6.35l1.05-1.05", "stroke": "currentColor", "stroke-width": "2.5", "stroke-linecap": "round"}]]},
};

const SVGNS = "http://www.w3.org/2000/svg";
function icon(name, size = 16) {
  const def = ICONS[name];
  const svg = document.createElementNS(SVGNS, "svg");
  const base = def.k === "line"
    ? { fill: "none", stroke: "currentColor", "stroke-width": "2.5", "stroke-linecap": "round", "stroke-linejoin": "round" }
    : { fill: "currentColor" };
  for (const [k, v] of Object.entries({ width: size, height: size, viewBox: "0 0 24 24", "aria-hidden": "true", ...base })) svg.setAttribute(k, v);
  for (const [tag, attrs] of def.els) {
    const el = document.createElementNS(SVGNS, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    svg.append(el);
  }
  return svg;
}

// Thème : appliqué avant le premier rendu par /theme.js (pas de script en ligne), même clé ici.
const THEME_KEY = "laboxpilot-theme";
function applyTheme() {
  let t = null;
  try { t = localStorage.getItem(THEME_KEY); } catch { /* stockage indisponible */ }
  if (t !== "dark" && t !== "light") t = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  document.documentElement.dataset.theme = t;
}
function toggleTheme() {
  try { localStorage.setItem(THEME_KEY, document.documentElement.dataset.theme === "dark" ? "light" : "dark"); } catch { /* idem */ }
  applyTheme();
}

// Barre latérale repliée (écran large), mémorisée dans le navigateur comme dans upandown ;
// sous 860 px elle devient un tiroir ouvert par le même bouton.
const SIDEBAR_KEY = "laboxpilot-sidebar-hidden";
function sidebarHidden() {
  try { return localStorage.getItem(SIDEBAR_KEY) === "1"; } catch { return false; }
}

// Menu épinglé (par défaut) ou désépinglé : réduit à ses icônes, déplié au survol.
const SIDEBAR_PIN_KEY = "laboxpilot-sidebar-unpinned";
function sidebarUnpinned() {
  try { return localStorage.getItem(SIDEBAR_PIN_KEY) === "1"; } catch { return false; }
}

// Bouton punaise commun aux panneaux latéraux (menu principal, panneau Réseaux de la Topologie) :
// mêmes icône, infobulles et état ; onChange(pinned) reçoit le nouvel état.
function pinButton(pinned, what, onChange) {
  const b = h("button", { class: "icon-btn pin-btn", type: "button" }, icon("pin", 16));
  const sync = () => {
    b.classList.toggle("on", pinned);
    b.setAttribute("aria-pressed", String(pinned));
    const label = pinned ? `Désépingler ${what} (repli automatique)` : `Épingler ${what}`;
    b.setAttribute("aria-label", label);
    b.title = label;
  };
  b.addEventListener("click", (e) => { e.stopPropagation(); pinned = !pinned; sync(); onChange(pinned); });
  sync();
  return b;
}

// Barre du haut, reprise d'upandown/Excalicloud : bouton de la barre latérale, marque, chemin de
// la page, puis thème clair/sombre, Paramètres, mode de connexion, utilisateur et déconnexion.
function topbar(route, app, side, scrim) {
  const mobile = () => matchMedia("(max-width: 860px)").matches;
  const hidden = sidebarHidden();
  const menuBtn = h("button", { class: "icon-btn menu-btn" + (hidden ? "" : " on"), "aria-expanded": String(!hidden),
    "aria-label": hidden ? "Afficher la barre latérale" : "Masquer la barre latérale",
    title: hidden ? "Afficher la barre latérale" : "Masquer la barre latérale" }, icon("menu"));
  const setDrawer = (open) => {
    side.classList.toggle("open", open);
    scrim.classList.toggle("hidden", !open);
    menuBtn.classList.toggle("open", open);
  };
  menuBtn.addEventListener("click", () => {
    if (mobile()) { setDrawer(!side.classList.contains("open")); return; }
    const v = !app.classList.contains("sidebar-hidden");
    app.classList.toggle("sidebar-hidden", v);
    menuBtn.classList.toggle("on", !v);
    menuBtn.setAttribute("aria-expanded", String(!v));
    const label = v ? "Afficher la barre latérale" : "Masquer la barre latérale";
    menuBtn.setAttribute("aria-label", label);
    menuBtn.title = label;
    try { localStorage.setItem(SIDEBAR_KEY, v ? "1" : "0"); } catch { /* stockage indisponible */ }
  });
  scrim.addEventListener("click", () => setDrawer(false));

  // Chemin : la rubrique, puis la page dynamique (console, enregistrement) s'il y en a une.
  const path = h("nav", { class: "path", "aria-label": "Chemin" });
  const segs = [{ label: route.label, path: route.path }];
  if (route.sub) segs.push({ label: route.sub });
  segs.forEach((s, k) => {
    const last = k === segs.length - 1;
    path.append(h("span", { class: "seg" },
      k ? h("span", { class: "sep" }, "›") : null,
      last ? h("span", { class: "current" }, s.label)
        : h("button", { onclick: () => go(s.path) }, s.label)));
  });

  // Bascule clair/sombre sur place (sans recharger la vue : la console reste connectée).
  const themeBtn = h("button", { class: "icon-btn" });
  const syncTheme = () => {
    const dark = document.documentElement.dataset.theme === "dark";
    const label = dark ? "Thème clair" : "Thème sombre";
    themeBtn.replaceChildren(icon(dark ? "sun" : "moon"));
    themeBtn.setAttribute("aria-label", label);
    themeBtn.title = label;
  };
  themeBtn.addEventListener("click", () => { toggleTheme(); syncTheme(); });
  syncTheme();

  // Utilisateur connecté, comme Excalicloud : cartouche du mode (oidc ou local) puis
  // l'identifiant (e-mail en OIDC, nom en local), et le bouton de déconnexion.
  const u = me.user;
  const oidc = u.provider === "oidc";
  const id = oidc ? (u.email || u.id) : u.name;
  const who = u.email && u.email !== u.name ? `${u.name} (${u.email})` : u.name;
  const whoami = me.mode === "none" ? null : h("span", { class: "whoami", title: `Connecté : ${who}${me.admin ? " · administrateur" : ""}` },
    h("span", { class: "auth-tag " + (oidc ? "oidc" : "local") }, oidc ? "oidc" : "local"),
    h("span", { class: "user-id" }, id));
  const logout = me.logout ? h("a", { class: "icon-btn", href: me.logout, "aria-label": `Se déconnecter (${who})`,
    title: `Connecté : ${who}\nCliquer pour se déconnecter` }, icon("logout")) : null;

  return h("header", { class: "topbar" },
    menuBtn,
    h("a", { class: "brand", href: "/", title: "laBoxPilot", onclick: (e) => { e.preventDefault(); go("/"); } },
      h("img", { src: "/favicon.svg", alt: "" }), h("span", {}, "laBoxPilot")),
    path,
    h("div", { class: "topbar-tools" },
      themeBtn,
      h("button", { class: "icon-btn settings-btn", onclick: () => settingsDialog(),
        "aria-label": me.pending ? `Paramètres (${me.pending} compte(s) à valider)` : "Paramètres",
        title: me.pending ? `Paramètres : ${me.pending} compte(s) à valider` : "Paramètres" },
        icon("settings"), me.pending ? h("span", { class: "dot-badge" }, me.pending) : null),
      whoami, logout));
}

function mcpURL(name) { return `${(me.publicUrl || location.origin).replace(/\/$/, "")}/mcp/${name}`; }

// --- Navigation ------------------------------------------------------------------------

const ROUTES = [
  { path: "/", label: "Instances", icon: "box", view: viewInstances },
  { path: "/topologie", label: "Topologie", icon: "topology", view: viewInfra },
  { path: "/timeline", label: "Time navigator", icon: "history", view: viewTimeline },
  { path: "/recordings", label: "Sessions", icon: "terminal", view: viewRecordings },
  { path: "/audit", label: "Journal", icon: "journal", view: viewAudit },
];
// Ancien nom de la vue Topologie (liens et favoris existants).
const RENAMED_PATHS = { "/infra": "/topologie" };

// Anciennes pages devenues onglets des Paramètres (liens et favoris existants).
const SETTINGS_PATHS = { "/account": "account", "/tokens": "tokens", "/users": "users" };

function go(path) {
  history.pushState({}, "", path);
  render();
}
window.addEventListener("popstate", render);

// Pages dynamiques : /console/<instance>, /recordings/<id>, /watch/<id>.
const DYNAMIC = [
  { prefix: "/console/", parent: "/", sub: (a) => `Console ${a}${consoleAsRoot() ? " (root)" : ""}`, view: (m, a) => viewConsole(m, a) },
  { prefix: "/recordings/", parent: "/recordings", sub: (a) => `Lecture ${a}`, view: (m, a) => viewPlayer(m, a) },
  { prefix: "/watch/", parent: "/recordings", sub: (a) => `Supervision ${a}`, view: (m, a) => viewWatch(m, a) },
];

function currentRoute() {
  const d = DYNAMIC.find((x) => location.pathname.startsWith(x.prefix) && location.pathname.length > x.prefix.length);
  if (d) {
    const arg = decodeURIComponent(location.pathname.slice(d.prefix.length));
    const parent = ROUTES.find((x) => x.path === d.parent);
    return { ...parent, sub: d.sub(arg), view: (m) => d.view(m, arg) };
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
  const legacyTab = SETTINGS_PATHS[location.pathname];
  if (legacyTab) history.replaceState({}, "", "/");
  if (RENAMED_PATHS[location.pathname]) history.replaceState({}, "", RENAMED_PATHS[location.pathname]);
  const route = currentRoute();
  const main = h("div", { class: "main" });
  const app = h("div", { class: "app" + (sidebarHidden() ? " sidebar-hidden" : "") + (sidebarUnpinned() ? " sidebar-unpinned" : "") });
  const sidePin = pinButton(!sidebarUnpinned(), "le menu", (pinned) => {
    app.classList.toggle("sidebar-unpinned", !pinned);
    try { localStorage.setItem(SIDEBAR_PIN_KEY, pinned ? "0" : "1"); } catch { /* stockage indisponible */ }
    if (!pinned) side.classList.remove("peek");
    window.dispatchEvent(new Event("resize")); // vues dont la mise en page dépend de la largeur
  });
  const side = h("aside", { class: "sidebar" },
    h("nav", {}, ROUTES.filter((r) => !r.admin || me.admin).map((r) =>
      h("a", { class: "nav" + (r.path === route.path ? " active" : ""), href: r.path, title: r.label,
        onclick: (e) => { e.preventDefault(); side.classList.remove("peek"); go(r.path); } },
        h("span", { class: "nav-ic" }, icon(r.icon, 18)), h("span", { class: "nav-label" }, r.label)))),
    h("div", { class: "spacer" }),
    h("div", { class: "sidebar-foot" },
      h("button", { class: "nav about-btn", title: "À propos de laBoxPilot : version et caractéristiques", onclick: () => aboutDialog() },
        h("span", { class: "nav-ic" }, icon("info", 18)),
        h("span", { class: "nav-label" }, "À propos", h("span", { class: "muted ver" }, me.version && me.version !== "dev" ? "v" + me.version : "dev"))),
      sidePin));
  // Menu désépinglé : réduit à ses icônes, il se déplie par-dessus le contenu au survol.
  side.addEventListener("mouseenter", () => { if (app.classList.contains("sidebar-unpinned")) side.classList.add("peek"); });
  side.addEventListener("mouseleave", () => side.classList.remove("peek"));
  side.addEventListener("focusin", () => { if (app.classList.contains("sidebar-unpinned")) side.classList.add("peek"); });
  side.addEventListener("focusout", (e) => { if (!side.contains(e.relatedTarget)) side.classList.remove("peek"); });
  const scrim = h("div", { class: "scrim hidden" });
  app.append(topbar(route, app, side, scrim), h("div", { class: "layout" }, scrim, side, main));
  $app.replaceChildren(app);
  if (legacyTab && !document.querySelector("dialog.settings[open]")) settingsDialog(legacyTab);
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
  const conn = h("span", { class: "conn", title: "Pastille d'activité de chaque instance : suivi en direct du journal" });
  main.append(h("div", { class: "head" }, h("h1", {}, "Instances"), h("div", { class: "spacer" }), conn,
    h("button", { class: "primary", onclick: () => createInstanceDialog(reload) }, "+ Nouvelle instance")), beatLegend(), list);

  async function reload() {
    const items = await api("GET", "/api/instances");
    if (!items.length) {
      list.replaceChildren(h("div", { class: "card empty", style: null }, "Aucune instance. Créez-en une pour qu'un assistant dispose d'un poste de travail isolé."));
      return;
    }
    list.replaceChildren(...items.map((i) => instanceCard(i, reload)));
  }
  await reload();
  if (!main.isConnected) return; // vue quittée pendant le chargement
  timer = setInterval(() => reload().catch(() => {}), 8000);
  const stopBeats = followBeats(conn);
  const stopGauges = followGauges();
  cleanup = () => { stopBeats(); stopGauges(); };
}

// --- Heartbeat d'activité --------------------------------------------------------------------
// Chaque carte d'instance porte une pastille qui s'allume un bref instant (~100 ms) à chaque
// appel MCP d'un assistant, dans une couleur qui dépend du résultat (légende en tête de vue).
// L'info-bulle donne le dernier appel. Source : le flux SSE du journal (/api/audit/stream),
// déjà filtré selon les droits ; l'événement est publié à la fin de l'appel (l'audit est écrit
// après l'appel). L'instantané initial renseigne le dernier appel sans allumer la pastille.

const BEAT_FLASH_MS = 100;
const beats = { last: new Map(), els: new Map() }; // instance → dernier appel MCP / pastille affichée

function beatKind(e) {
  if (!e.ok) return "err";
  if (e.exitCode != null && e.exitCode !== 0) return "warn";
  if (e.args && e.args.as_root) return "root";
  return "ok";
}

const BEAT_LABEL = { ok: "succès", warn: "sortie non nulle", err: "erreur", root: "root (as_root)" };
const isMcpEvent = (e) => e.instance && !e.tool.startsWith("ui:");

function beatAgo(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h`;
  return `${Math.floor(s / 86400)} j`;
}

function beatLegend() {
  return h("div", { class: "beat-legend muted", title: "Pastille d'activité : s'allume brièvement à chaque appel MCP d'un assistant" },
    h("span", {}, "Pastille d'activité (appel MCP) :"),
    ["ok", "warn", "err", "root"].map((k) => h("span", { class: "beat-key" },
      h("span", { class: "beat-dot lit", "data-kind": k }), BEAT_LABEL[k])));
}

// Met à jour l'info-bulle et le libellé d'après le dernier appel connu ; flash : allume la pastille.
function paintBeat(el, flash) {
  const e = beats.last.get(el.dataset.instance);
  const dot = el.firstChild, ago = el.lastChild;
  if (!e) {
    el.title = "Aucun appel MCP récent";
    el.setAttribute("aria-label", "Activité : aucun appel MCP récent");
    ago.textContent = "";
    return;
  }
  const kind = beatKind(e);
  const age = Date.now() - new Date(e.time).getTime();
  ago.textContent = beatAgo(age);
  const msg = eventMessage(e);
  el.title = `Dernier appel MCP : ${e.tool} (${BEAT_LABEL[kind]})\n` +
    (msg ? msg.slice(0, 160) + "\n" : "") + `${fmtDate(e.time)} · jeton ${e.tokenName || "?"}` + (e.durationMs ? ` · ${fmtDuration(e.durationMs)}` : "");
  el.setAttribute("aria-label", `Activité : dernier appel MCP ${e.tool}, ${BEAT_LABEL[kind]}, il y a ${beatAgo(age)}`);
  if (flash) { // une rafale d'appels donne une suite de flashs ; le dernier fixe la couleur
    dot.dataset.kind = kind;
    dot.classList.add("lit");
    clearTimeout(dot._off);
    dot._off = setTimeout(() => dot.classList.remove("lit"), BEAT_FLASH_MS);
  }
}

function beatEl(name) {
  const el = h("span", { class: "beat", role: "img", "data-instance": name },
    h("span", { class: "beat-dot" }), h("span", { class: "beat-ago" }));
  beats.els.set(name, el);
  paintBeat(el, false);
  return el;
}

// Abonnement au flux du journal tant que la vue Instances (ou Topologie) est affichée ; renvoie la
// fonction d'arrêt. onEvent : appelé pour chaque nouvel événement (tous outils, y compris ui:*).
function followBeats(conn, onEvent) {
  let es = null, retry = null, closed = false;
  const setConn = (cls, text) => { conn.className = "conn " + cls; conn.textContent = text; };
  const visibleEls = () => [...beats.els].filter(([, el]) => el.isConnected);
  // Libellés « il y a », une fois par seconde (rien n'est recréé).
  const tick = setInterval(() => {
    for (const [name, el] of visibleEls()) if (beats.last.has(name)) paintBeat(el, false);
  }, 1000);
  function connect() {
    clearTimeout(retry);
    if (closed) return;
    es = new EventSource("/api/audit/stream?n=300");
    setConn("", "activité : connexion…");
    es.addEventListener("snapshot", (ev) => {
      setConn("ok", "activité en direct");
      beats.last.clear();
      for (const e of JSON.parse(ev.data) || []) { // du plus récent au plus ancien
        if (isMcpEvent(e) && !beats.last.has(e.instance)) beats.last.set(e.instance, e);
      }
      for (const [, el] of visibleEls()) paintBeat(el, false);
    });
    es.onmessage = (ev) => {
      const e = JSON.parse(ev.data);
      if (onEvent) onEvent(e);
      if (!isMcpEvent(e)) return;
      beats.last.set(e.instance, e);
      const el = beats.els.get(e.instance);
      if (el && el.isConnected) paintBeat(el, true);
    };
    es.onerror = () => {
      if (es.readyState !== EventSource.CLOSED) { setConn("ko", "activité : reconnexion…"); return; }
      setConn("ko", "activité : déconnecté");
      es.close();
      retry = setTimeout(() => api("GET", "/api/audit?n=1").then(connect, () => { retry = setTimeout(connect, 10000); }), 3000);
    };
  }
  connect();
  return () => { closed = true; clearTimeout(retry); clearInterval(tick); if (es) es.close(); beats.els.clear(); };
}

// --- Volume de travail (/work) ------------------------------------------------------------

function workMount(i) { return i.work && i.work.source ? i.work : { type: "volume", source: `laboxpilot-${i.name}-work` }; }

// Ligne « /work ← volume » de la carte : le seul dossier accessible aux outils MCP.
function workLine(i) {
  const w = workMount(i), bind = w.type === "bind";
  return h("div", {
    class: "work-line" + (bind ? " bind" : ""),
    title: (bind ? `Dossier de l'hôte ${w.source}` : `Volume Docker ${w.source}${w.reused ? " (repris à la création)" : ""}`)
      + " monté sur /work : seul dossier accessible aux outils MCP, conservé quand le conteneur est recréé.",
  }, h("span", { class: "wk-path" }, "/work"), h("span", { class: "wk-arrow" }, "←"),
    h("span", { class: "badge wk-type" }, bind ? "dossier hôte" : w.reused ? "volume repris" : "volume"),
    h("span", { class: "wk-src" }, w.source));
}

// --- Jauges RAM / vCPU ---------------------------------------------------------------------
/* Sur chaque carte : la barre représente l'allocation (limite du conteneur), le remplissage
   l'usage réel mesuré par Docker (instance démarrée), le trait « min » le minimum autorisé.
   Info-bulle : allocation en multiple du minimum et part de l'hôte (si Docker la donne).
   Mesures : GET /api/instances/stats toutes les 5 s tant que la vue est affichée. */

const gauges = { usage: new Map(), host: null, els: new Map() }; // instance → usage / ressources hôte / élément

function fmtMB(mb) {
  if (mb < 1024) return `${Math.round(mb)} Mo`;
  return `${(mb / 1024).toLocaleString("fr-FR", { maximumFractionDigits: 1 })} Go`;
}
const fmtCPU = (n) => n.toLocaleString("fr-FR", { maximumFractionDigits: n < 1 ? 2 : 1 });
const pct = (a, b) => Math.max(0, Math.min(100, b > 0 ? (a / b) * 100 : 0));

function gaugeRow(label, ico) {
  const fill = h("span", { class: "g-fill" });
  const min = h("span", { class: "g-min" });
  const bar = h("span", { class: "g-bar" }, fill, min);
  const val = h("span", { class: "g-val" });
  const row = h("div", { class: "g-row", role: "img" }, h("span", { class: "g-label" }, icon(ico, 16), h("span", {}, label)), bar, val);
  return { row, fill, min, val };
}

function paintGauges(el) {
  const i = el._inst, u = gauges.usage.get(i.name), host = gauges.host, L = me.limits;
  const running = i.status === "running";
  const rows = [
    { g: el._ram, used: u && u.memMB, alloc: i.memoryMB, min: L.minMemoryMB, fmt: fmtMB, hostTotal: host && host.memMB, unit: "" },
    { g: el._cpu, used: u && u.cpus, alloc: i.cpus, min: L.minCPUs, fmt: fmtCPU, hostTotal: host && host.cpus, unit: " vCPU" },
  ];
  for (const r of rows) {
    const p = r.used != null ? pct(r.used, r.alloc) : 0;
    r.g.fill.style.width = p + "%";
    r.g.fill.dataset.level = p >= 95 ? "crit" : p >= 80 ? "high" : "ok";
    r.g.min.style.left = pct(r.min, r.alloc) + "%";
    r.g.row.classList.toggle("idle", !running || r.used == null);
    r.g.val.textContent = (running && r.used != null ? `${r.fmt(r.used)} / ` : "") + r.fmt(r.alloc) + r.unit;
    const times = r.alloc / r.min;
    const tip = [`Alloué : ${r.fmt(r.alloc)}${r.unit}, soit ${times.toLocaleString("fr-FR", { maximumFractionDigits: 1 })} × le minimum (${r.fmt(r.min)}${r.unit})`];
    if (r.hostTotal) tip.push(`${pct(r.alloc, r.hostTotal).toLocaleString("fr-FR", { maximumFractionDigits: 1 })} % de l'hôte (${r.fmt(r.hostTotal)}${r.unit})`);
    if (running && r.used != null) tip.push(`Utilisé : ${r.fmt(r.used)}${r.unit} (${Math.round(p)} % de l'allocation)`);
    else tip.push(running ? "Usage : mesure en cours" : "Usage : instance arrêtée");
    r.g.row.title = tip.join("\n");
    r.g.row.setAttribute("aria-label", tip.join(". "));
  }
}

function gaugesEl(i) {
  const ram = gaugeRow("RAM", "ram"), cpu = gaugeRow("vCPU", "chip");
  const el = h("div", { class: "gauges" }, ram.row, cpu.row);
  Object.assign(el, { _inst: i, _ram: ram, _cpu: cpu });
  gauges.els.set(i.name, el);
  paintGauges(el);
  return el;
}

// Interroge les mesures tant que la vue Instances (ou Topologie) est affichée ; renvoie la fonction
// d'arrêt. onPoll : appelé après chaque mesure reçue.
function followGauges(onPoll) {
  let stopped = false, t = null;
  async function poll() {
    try {
      const st = await api("GET", "/api/instances/stats");
      if (stopped) return;
      gauges.host = st.host || null;
      gauges.usage = new Map(Object.entries(st.instances || {}));
      for (const [, el] of gauges.els) if (el.isConnected) paintGauges(el);
      if (onPoll) onPoll();
    } catch { /* mesure indisponible : les jauges montrent l'allocation seule */ }
    if (!stopped) t = setTimeout(poll, 5000);
  }
  poll();
  return () => { stopped = true; clearTimeout(t); gauges.els.clear(); };
}

// --- Vue Topologie ----------------------------------------------------------------------------------
/* Schéma de l'infrastructure, dessiné en SVG côté client (aucune bibliothèque) : l'hôte Docker,
   laBoxPilot (point d'entrée MCP, docker exec via le socket-proxy), un réseau bridge par instance
   avec son conteneur (état, jauges RAM / vCPU, accès root), les ports publiés sur l'hôte (adresse
   d'écoute → port du conteneur), le volume de travail monté sur /work (NAS : volume nommé, dossier :
   dossier de l'hôte) et le nombre de snapshots de l'instance (ligne au bas du conteneur). Couleurs par variables CSS : lisible en clair et en sombre.
   En direct : le flux SSE du journal redessine le schéma après chaque action sur une instance
   (création, ports, arrêt...) et fait clignoter le lien exec à chaque appel MCP ; états et
   mesures sont relus toutes les 5 à 8 s. */

const INFRA = { PAD: 16, CP: 184, CW: 244, GAP: 20, PILL: 24, MAXPILLS: 3, CH: 150, VH: 56, LANE: 30, MH: 32, TRUNK: 40 };

/* Zone réseaux : tous les réseaux bridge d'une rangée sont dessinés au même endroit, sous les
   conteneurs, en barres (bus) ; chaque interface d'instance y descend avec un point de jonction.
   - réseau propre (laboxpilot-<nom>) que personne d'autre n'utilise : segment court sous son
     instance, en bleu ; ces segments partagent une même ligne ;
   - réseau partagé (réseau géré ajouté par l'onglet Réseaux, ou réseau propre rejoint par une
     autre instance) : barre sur toute la rangée, une couleur par réseau. */
// Couleur stable par réseau partagé : rang tiré d'un hachage du nom dans la palette
// --xc0..--xc5 (style.css) ; en cas de collision dans le schéma, rang libre suivant.
const XNET_COLORS = 6;
function xnetColors(items) {
  const names = [...new Set(items.flatMap((i) => i.networks || []))].sort();
  const out = new Map(), used = new Set();
  for (const n of names) {
    let h = 0;
    for (const c of n) h = (h * 31 + c.codePointAt(0)) >>> 0;
    let k = h % XNET_COLORS;
    for (let t = 0; t < XNET_COLORS && used.has(k); t++) k = (k + 1) % XNET_COLORS;
    used.add(k); out.set(n, k);
  }
  return out;
}

// Accès Internet des réseaux (nom → autorisé), d'après l'état Docker renvoyé avec chaque instance.
// Un réseau internal n'a ni passerelle ni NAT : seuls les réseaux autorisés sont reliés à Internet.
function netAccess(items, nets) {
  const m = new Map();
  for (const n of nets || []) m.set(n.name, !!n.internet);
  for (const i of items) for (const [n, ok] of Object.entries(i.internet || {})) m.set(n, ok);
  return m;
}
// Une instance sort sur Internet (et ses ports publiés fonctionnent) si l'un de ses réseaux est
// autorisé : Docker ne publie pas de ports sur un réseau internal.
const instOnline = (i, acc) => [`laboxpilot-${i.name}`, ...(i.networks || [])].some((n) => acc.get(n) === true);
const netState = (acc, n) => (acc.get(n) === true ? "Internet" : acc.get(n) === false ? "interne" : "état inconnu");

function infraLanes(row, all) {
  const owner = (n) => all.find((o) => `laboxpilot-${o.name}` === n);
  const joined = (n) => all.some((o) => (o.networks || []).includes(n));
  const names = [];
  for (const i of row) { // ordre : réseau propre partagé, puis réseaux ajoutés
    const own = `laboxpilot-${i.name}`;
    for (const n of [own, ...(i.networks || [])]) if (!names.includes(n) && (n !== own || joined(n))) names.push(n);
  }
  return {
    private: row.filter((i) => !joined(`laboxpilot-${i.name}`)),
    shared: names.map((n) => {
      const own = owner(n);
      return {
        name: n, owner: own ? own.name : "",
        all: all.filter((o) => (o.networks || []).includes(n) || o === own).map((o) => o.name),
        members: row.filter((i) => (i.networks || []).includes(n) || i === own),
      };
    }),
  };
}

function svg(tag, attrs, ...kids) {
  const el = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs || {})) if (v != null && v !== false) el.setAttribute(k, v);
  for (const k of kids.flat()) if (k != null && k !== false) el.append(typeof k === "string" ? document.createTextNode(k) : k);
  return el;
}
const svgText = (x, y, text, cls, extra) => svg("text", { x, y, class: cls, ...extra }, text);
const svgTip = (text) => svg("title", {}, text);
// Icône du jeu ICONS placée dans le schéma (svg imbriqué).
const svgIcon = (name, x, y, size, cls) => { const e = icon(name, size); e.setAttribute("x", x); e.setAttribute("y", y); if (cls) e.setAttribute("class", cls); return e; };

// Volume nommé : NAS à quatre baies (46 × 56).
function infraNAS(x, y) {
  const g = svg("g", { class: "nas" },
    svg("rect", { x, y, width: 46, height: 56, rx: 5, class: "nas-body" }),
    svg("path", { d: `M${x} ${y + 12}h46M${x + 6} ${y + 6}h12`, class: "nas-line" }),
    svg("circle", { cx: x + 39, cy: y + 6, r: 2, class: "nas-led" }));
  for (let k = 0; k < 4; k++) {
    const bx = x + 4 + k * 10;
    g.append(svg("rect", { x: bx, y: y + 16, width: 8, height: 36, rx: 1.5, class: "nas-bay" }),
      svg("path", { d: `M${bx + 2} ${y + 21}h4M${bx + 2} ${y + 24}h4`, class: "nas-line" }),
      svg("circle", { cx: bx + 4, cy: y + 46, r: 1.4, class: "nas-led" }));
  }
  return g;
}

// Dossier de l'hôte (bind) : dossier (52 × 44), centré sur la même largeur que le NAS.
function infraFolder(x, y) {
  return svg("g", { class: "folder" },
    svg("path", { d: `M${x - 3} ${y + 14}v-8a3 3 0 0 1 3 -3h14l5 5h27a3 3 0 0 1 3 3v3z`, class: "fd-back" }),
    svg("rect", { x: x - 3, y: y + 14, width: 52, height: 38, rx: 3, class: "fd-front" }),
    svg("path", { d: `M${x + 5} ${y + 24}h18`, class: "fd-line" }));
}
// Petites icônes des volumes supplémentaires (24 × 26), centrées sur x.
function infraMiniNAS(x, y) {
  const g = svg("g", { class: "nas" }, svg("rect", { x: x - 12, y, width: 24, height: 26, rx: 3, class: "nas-body" }));
  for (let k = 0; k < 3; k++) g.append(svg("rect", { x: x - 9 + k * 6.5, y: y + 7, width: 5, height: 16, rx: 1, class: "nas-bay" }));
  return g;
}
function infraMiniFolder(x, y) {
  return svg("g", { class: "folder" },
    svg("path", { d: `M${x - 13} ${y + 8}v-4a2 2 0 0 1 2 -2h7l3 3h13a2 2 0 0 1 2 2v1z`, class: "fd-back" }),
    svg("rect", { x: x - 13, y: y + 8, width: 26, height: 18, rx: 2, class: "fd-front" }));
}
// Point de jonction d'une connexion réseau (MCP, docker exec, port publié, NAT, interfaces).
const jdot = (x, y, cls) => svg("circle", { cx: x, cy: y, r: 3.5, class: "jdot" + (cls ? " " + cls : "") });
const clip = (s, n) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

// Bloc de jauge SVG (allocation = largeur, usage = remplissage, trait = minimum) ; mis à jour en place.
function infraGauge(x, y, w, label) {
  const fill = svg("rect", { x: x + 40, y: y - 8, width: 0, height: 8, rx: 2, class: "ig-fill" });
  const min = svg("line", { x1: x + 40, x2: x + 40, y1: y - 10, y2: y + 2, class: "ig-min" });
  const val = svgText(x + w, y, "", "ig-val", { "text-anchor": "end" });
  const tip = svgTip("");
  const g = svg("g", { class: "ig" }, tip, svgText(x, y, label, "ig-label"),
    svg("rect", { x: x + 40, y: y - 8, width: w - 124, height: 8, rx: 2, class: "ig-bar" }), fill, min, val);
  return { g, fill, min, val, tip, x: x + 40, w: w - 124 };
}

function paintInfraGauges(ref) {
  const i = ref.inst, u = gauges.usage.get(i.name), L = me.limits, host = gauges.host;
  const running = i.status === "running";
  for (const r of [
    { g: ref.ram, used: u && u.memMB, alloc: i.memoryMB, min: L.minMemoryMB, fmt: fmtMB, unit: "", total: host && host.memMB },
    { g: ref.cpu, used: u && u.cpus, alloc: i.cpus, min: L.minCPUs, fmt: fmtCPU, unit: " vCPU", total: host && host.cpus },
  ]) {
    const p = running && r.used != null ? pct(r.used, r.alloc) : 0;
    r.g.fill.setAttribute("width", (r.g.w * p) / 100);
    r.g.fill.dataset.level = p >= 95 ? "crit" : p >= 80 ? "high" : "ok";
    const mx = r.g.x + (r.g.w * pct(r.min, r.alloc)) / 100;
    r.g.min.setAttribute("x1", mx); r.g.min.setAttribute("x2", mx);
    r.g.g.classList.toggle("idle", !running || r.used == null);
    r.g.val.textContent = (running && r.used != null ? `${r.fmt(r.used)} / ` : "") + r.fmt(r.alloc) + r.unit;
    r.g.tip.textContent = `Alloué : ${r.fmt(r.alloc)}${r.unit} (${(r.alloc / r.min).toLocaleString("fr-FR", { maximumFractionDigits: 1 })} × le minimum ${r.fmt(r.min)}${r.unit})`
      + (r.total ? `, ${pct(r.alloc, r.total).toLocaleString("fr-FR", { maximumFractionDigits: 1 })} % de l'hôte` : "")
      + (running && r.used != null ? `\nUtilisé : ${r.fmt(r.used)}${r.unit}` : "");
  }
}

// Construit le schéma pour une largeur disponible (instances sur plusieurs rangées au besoin) ;
// renvoie le SVG et les références des éléments vivants.
function infraDiagram(items, avail, snaps, nets) {
  const { PAD, CP, CW, GAP, PILL, MAXPILLS, CH, TRUNK } = INFRA;
  const refs = new Map(); // instance → { inst, ram, cpu, exec, dot }
  const ax = PAD + 16, aw = CP; // laBoxPilot, en haut à gauche du cadre de l'hôte
  const spine = ax + 24; // descente de la ligne docker exec vers chaque rangée
  const X0 = ax + 40; // première colonne d'instance
  const cols = Math.max(1, Math.min(items.length || 1, Math.floor((avail - X0 - TRUNK - PAD + GAP) / (CW + GAP))));
  const W = Math.max(X0 + cols * (CW + GAP) - GAP + TRUNK + PAD, 620);
  const TX = W - PAD - 18; // descente de la sortie Internet (NAT), à droite des rangées
  const HY = 92; // haut du cadre de l'hôte
  const LY = HY + 18; // haut de laBoxPilot
  const rows = [], xc = xnetColors(items), acc = netAccess(items, nets);
  let top = LY + 68 + 22;
  for (let k = 0; k < Math.max(items.length, 1); k += cols) {
    const row = items.slice(k, k + cols);
    const pills = Math.min(MAXPILLS + 1, Math.max(1, ...row.map((i) => (i.ports || []).length)));
    const r = { items: row, PY: top };
    r.BUS = r.PY + pills * PILL + 18; // ligne docker exec
    r.CY = r.BUS + 30; // haut des conteneurs
    r.lanes = infraLanes(row, items);
    for (const ln of r.lanes.shared) ln.color = xc.get(ln.name) || 0;
    r.acc = acc;
    // Rangée reliée à Internet : un réseau autorisé y est dessiné (réseau propre ou barre partagée).
    r.online = row.some((i) => acc.get(`laboxpilot-${i.name}`) === true) || r.lanes.shared.some((l) => acc.get(l.name) === true);
    r.NATY = r.CY + CH + 21; // ligne de sortie NAT, au-dessus de la zone réseaux
    r.NZ = r.CY + CH + 36; // haut de la zone réseaux
    r.privY = r.lanes.private.length ? r.NZ : null; // ligne des réseaux propres non partagés
    r.sharedY = r.NZ + (r.lanes.private.length ? INFRA.LANE : 0);
    r.VY = r.sharedY + r.lanes.shared.length * INFRA.LANE + 26; // haut des volumes
    r.mounts = Math.max(0, ...row.map((i) => (i.mounts || []).length)); // volumes supplémentaires, empilés sous /work
    top = r.VY + INFRA.VH + 26 + (r.mounts ? r.mounts * INFRA.MH + 4 : 0);
    rows.push(r);
  }
  const HB = top - 6; // bas de l'hôte
  const H = HB + PAD;
  const root = svg("svg", { class: "infra", viewBox: `0 0 ${W} ${H}`, width: W, height: H, role: "img",
    "aria-label": `Schéma : hôte Docker, laBoxPilot et ${items.length} instance(s), réseaux, ports publiés et volumes de travail` });
  root.append(svg("defs", {},
    svg("marker", { id: "ia-arrow", viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: "auto-start-reverse" },
      svg("path", { d: "M0 0L10 5L0 10z", class: "ia-head" }))));

  // Extérieur : assistants IA (au-dessus de laBoxPilot) et Internet (sortie NAT des réseaux).
  root.append(svg("g", { class: "ext" },
    svgTip("Clients MCP (claude.ai, Claude Code, ChatGPT...) : un jeton Bearer par instance"),
    svg("rect", { x: ax, y: PAD - 6, width: aw, height: 40, rx: 8 }),
    svgText(ax + aw / 2, PAD + 19, "Assistants IA (clients MCP)", "t-b", { "text-anchor": "middle" })));
  root.append(svg("line", { x1: ax + 60, y1: PAD + 34, x2: ax + 60, y2: LY, class: "lk mcp" }),
    jdot(ax + 60, PAD + 34, "mcp"), jdot(ax + 60, LY, "mcp"),
    svgText(ax + 68, HY - 10, "HTTPS /mcp/<instance>", "t-s"));
  const ix = W - PAD - 160;
  const anyOnline = rows.some((r) => r.online);
  root.append(svg("g", { class: "ext cloud" + (anyOnline ? "" : " off") },
    svgTip(anyOnline ? "Sortie Internet des instances : seuls les réseaux autorisés (bridge avec NAT) y sont reliés ; pas d'entrée sans port publié"
      : "Aucun réseau n'a accès à Internet (réseaux internal : ni passerelle ni NAT)"),
    svg("rect", { x: ix, y: PAD - 6, width: 160, height: 40, rx: 20 }),
    svgText(ix + 80, PAD + 19, "Internet", "t-b", { "text-anchor": "middle" })));
  if (anyOnline) {
    // Sortie NAT : descend d'Internet le long du bord droit jusqu'à la dernière rangée qui a un
    // réseau autorisé (infraNetZone).
    const last = rows.filter((r) => r.online).pop();
    const natTip = svgTip("Sortie Internet (NAT) : seuls les réseaux autorisés y sont reliés ; les réseaux restent isolés entre eux");
    root.append(svg("g", { class: "nat" }, natTip,
      svg("line", { x1: TX, y1: PAD + 34, x2: TX, y2: last.NATY, class: "lk nat" }),
      jdot(TX, PAD + 34, "nat")),
    svgText(TX - 8, HY - 10, "sortie NAT des réseaux autorisés", "t-s", { "text-anchor": "end" }));
  } else if (items.length) {
    root.append(svgText(TX - 8, HY - 10, "aucun réseau autorisé vers Internet", "t-s", { "text-anchor": "end" }));
  }

  // Hôte Docker.
  const host = gauges.host;
  root.append(svg("rect", { x: PAD, y: HY, width: W - 2 * PAD, height: HB - HY, rx: 12, class: "host" }),
    svgText(ax + aw + 24, HY + 34, "Hôte Docker", "t-h"),
    svgText(ax + aw + 24, HY + 52, (host ? `${fmtCPU(host.cpus)} vCPU · ${fmtMB(host.memMB)} · ` : "")
      + (items.some((i) => (i.ports || []).length) ? "ports publiés : adresse d'écoute → port du conteneur" : "aucun port publié sur l'hôte"), "t-s"));

  // laBoxPilot : point d'entrée MCP et consoles ; exécute dans les conteneurs par docker exec.
  root.append(svg("g", { class: "lbp" },
    svgTip("laBoxPilot : point d'entrée MCP, interface web et consoles ; agit sur Docker via docker-socket-proxy"),
    svg("rect", { x: ax, y: LY, width: aw, height: 68, rx: 10 }),
    svgText(ax + 14, LY + 24, "laBoxPilot", "t-b"),
    svgText(ax + 14, LY + 42, "MCP · console · API", "t-s"),
    svgText(ax + 14, LY + 58, "via docker-socket-proxy", "t-s")));
  if (!items.length) {
    root.append(svgText(X0, rows[0].CY + 20, "Aucune instance.", "t-b"),
      svgText(X0, rows[0].CY + 40, "Créez-en une depuis la vue Instances.", "t-s"));
  }
  // Ligne docker exec : descend de laBoxPilot, une branche par rangée.
  if (items.length) {
    root.append(svg("line", { x1: spine, y1: LY + 68, x2: spine, y2: rows[rows.length - 1].BUS, class: "lk exec-bus" }),
      svgText(spine + 8, LY + 84, "docker exec", "t-s"));
  }
  rows.forEach((r) => {
    if (!r.items.length) return;
    const last = X0 + (r.items.length - 1) * (CW + GAP) + 28;
    root.append(svg("line", { x1: spine, y1: r.BUS, x2: last, y2: r.BUS, class: "lk exec-bus" }));
    const zone = infraNetZone(root, r, X0, X0 + r.items.length * (CW + GAP) - GAP, TX);
    r.items.forEach((i, k) => infraInstance(root, refs, i, X0 + k * (CW + GAP), r, (snaps && snaps.get(i.name)) || []));
    infraNetLinks(root, r, X0, zone);
    if (r.stubs.length) root.append(jdot(TX, r.NATY, "nat"));
  });
  return { el: root, refs };
}

// Zone réseaux d'une rangée : barres (dessinées avant les instances) ; renvoie les libellés, posés
// au-dessus des liens par infraNetLinks pour rester lisibles.
function infraNetZone(root, r, x0, x1, tx) {
  const { CW, GAP, LANE } = INFRA;
  const bars = svg("g", { class: "nets" }), labels = svg("g", { class: "net-labels" });
  root.append(bars);
  // Sorties NAT de la rangée : une par réseau autorisé, au droit de son instance propriétaire si
  // elle est dans la rangée, sinon au bout droit de sa barre.
  r.stubs = [];
  for (const i of r.items) {
    const own = `laboxpilot-${i.name}`;
    if (r.acc.get(own) !== true) continue;
    const so = r.lanes.shared.findIndex((l) => l.name === own);
    r.stubs.push({ net: own, x: x0 + r.items.indexOf(i) * (CW + GAP) + CW - 14, y: (so < 0 ? r.privY : r.sharedY + so * LANE) + 11,
      color: so < 0 ? null : r.lanes.shared[so].color });
  }
  r.lanes.shared.forEach((ln, k) => {
    if (r.acc.get(ln.name) !== true || r.items.some((i) => `laboxpilot-${i.name}` === ln.name)) return;
    r.stubs.push({ net: ln.name, x: x1 - 4, y: r.sharedY + k * LANE + 11, color: ln.color });
  });
  // Ligne de sortie NAT de la rangée (sous les liens /work et volumes) : du premier réseau autorisé
  // jusqu'à la descente Internet ; chaque réseau autorisé y monte par un lien (infraNetLinks).
  if (r.stubs.length) {
    bars.append(svg("g", { class: "nat" },
      svgTip("Sortie Internet (NAT) des réseaux autorisés de cette rangée"),
      svg("line", { x1: Math.min(...r.stubs.map((st) => st.x)), y1: r.NATY, x2: tx, y2: r.NATY, class: "lk nat" })));
  }
  for (const i of r.lanes.private) {
    const x = x0 + r.items.indexOf(i) * (CW + GAP), y = r.privY, n = `laboxpilot-${i.name}`, ok = r.acc.get(n) === true;
    bars.append(svg("g", { class: "netbar own" + (ok ? "" : " closed") },
      svgTip(`Réseau bridge ${n} : propre à ${i.name}, isolé des autres instances, `
        + (ok ? "accès Internet autorisé (NAT)" : r.acc.get(n) === false ? "accès Internet interdit (internal : ni passerelle ni NAT)" : "accès Internet inconnu")),
      svg("rect", { x: x + 4, y, width: CW - 8, height: 22, rx: 11 })));
    labels.append(svgText(x + 28, y + 15, clip(`${n} · ${netState(r.acc, n)}`, 30), "t-netbar own"));
  }
  r.lanes.shared.forEach((ln, k) => {
    const y = r.sharedY + k * LANE, others = ln.all.filter((n) => !ln.members.includes(r.items.find((i) => i.name === n)));
    const ok = r.acc.get(ln.name) === true;
    bars.append(svg("g", { class: "netbar" + (ok ? "" : " closed"), "data-xc": ln.color },
      svgTip(`Réseau ${ln.name}${ln.owner ? ` (réseau propre de ${ln.owner}, rejoint par d'autres instances : rattachement hérité, à remplacer par un réseau partagé)` : " (réseau partagé, toujours interne)"}\n`
        + `Accès Internet : ${ok ? "autorisé (NAT)" : r.acc.get(ln.name) === false ? "interdit (internal)" : "inconnu"}\n`
        + `Instances reliées : ${ln.all.join(", ")}\nConnexions par l'onglet Réseaux de la configuration d'instance`),
      svg("rect", { x: x0 - 22, y, width: x1 - x0 + 22, height: 22, rx: 11 })));
    labels.append(svgText(x0 - 8, y + 15, clip(`${ln.name} · ${netState(r.acc, ln.name)} · ${ln.owner ? `propre à ${ln.owner} · ⚠ hérité` : "partagé"}`
      + (others.length ? ` · aussi : ${others.join(", ")}` : ""), 64), "t-netbar", { "data-xc": ln.color }));
  });
  return labels;
}

// Une interface par réseau : descente depuis le bas du conteneur jusqu'à la barre, point de jonction.
function infraNetLinks(root, r, x0, labels) {
  const { CW, GAP, CH, LANE } = INFRA;
  const links = svg("g", { class: "netlinks" });
  r.items.forEach((i, idx) => {
    const x = x0 + idx * (CW + GAP), own = `laboxpilot-${i.name}`;
    const ifs = [own, ...(i.networks || [])];
    ifs.forEach((n, k) => {
      const priv = n === own && r.lanes.private.includes(i);
      const s = r.lanes.shared.findIndex((l) => l.name === n);
      if (!priv && s < 0) return;
      const y = (priv ? r.privY : r.sharedY + s * LANE) + 11, lx = x + CW - 34 - k * 16;
      links.append(svg("g", { class: "netlink" + (priv ? " own" : ""), "data-xc": priv ? null : r.lanes.shared[s].color },
        svgTip(`${i.name} : interface sur ${n}`),
        svg("line", { x1: lx, y1: r.CY + CH, x2: lx, y2: y, class: "halo" }),
        svg("line", { x1: lx, y1: r.CY + CH, x2: lx, y2: y }),
        svg("circle", { cx: lx, cy: y, r: 3.5 })));
    });
  });
  // Réseau autorisé → sortie NAT : lien gris (couleur de la sortie NAT), point de la couleur du réseau sur sa barre.
  for (const st of r.stubs) {
    links.append(svg("g", { class: "netlink" + (st.color == null ? " own" : ""), "data-xc": st.color },
      svgTip(`${st.net} : accès Internet autorisé (NAT)`),
      svg("line", { x1: st.x, y1: r.NATY + 4, x2: st.x, y2: st.y, class: "halo" }),
      svg("line", { x1: st.x, y1: r.NATY, x2: st.x, y2: st.y, class: "nat-stub" }),
      jdot(st.x, r.NATY, "nat"), svg("circle", { cx: st.x, cy: st.y, r: 3.5 })));
  }
  root.append(links, labels);
}

// Volumes supplémentaires d'une instance, empilés sous /work : un lien vers le conteneur (flèche),
// une petite icône (volume Docker ou dossier de l'hôte), la cible et la source.
function infraMounts(g, i, x, r) {
  const mounts = i.mounts || [];
  if (!mounts.length) return;
  const { CH, VH, MH } = INFRA;
  const tx = x + 18, ix = x + 53, y0 = r.VY + VH + 12;
  const last = y0 + (mounts.length - 1) * MH + 13;
  g.append(svg("line", { x1: tx, y1: last, x2: tx, y2: r.CY + CH + 8, class: "halo" }),
    svg("line", { x1: tx, y1: last, x2: tx, y2: r.CY + CH, class: "lk work extra", "marker-end": "url(#ia-arrow)" }));
  mounts.forEach((m, k) => {
    const y = y0 + k * MH, bind = m.type === "bind";
    const src = m.source.length > 24 ? "…" + m.source.slice(-23) : m.source;
    g.append(svg("g", { class: "vol extra" + (bind ? " bind" : "") },
      svgTip(`${bind ? "Dossier de l'hôte" : "Volume Docker"} ${m.source} monté sur ${m.target}${m.readOnly ? " en lecture seule" : ""}\n`
        + "Volume supplémentaire : accessible aux commandes et services de l'instance (les outils de fichiers MCP restent limités à /work)"),
      svg("rect", { x: tx - 6, y: y - 2, width: INFRA.CW - 36, height: MH - 4, class: "vol-hit" }),
      svg("line", { x1: tx, y1: y + 13, x2: ix - 14, y2: y + 13, class: "lk work extra" }),
      bind ? infraMiniFolder(ix, y) : infraMiniNAS(ix, y),
      svgText(ix + 22, y + 10, clip(m.target, 30) + (m.readOnly ? "  (lecture seule)" : ""), "t-work"),
      svgText(ix + 22, y + 24, src, "t-mono t-src")));
  });
}

// Date courte (jj/mm hh:mm) pour les cartes du schéma.
function shortDate(v) {
  const d = new Date(v);
  return isNaN(d) ? "" : d.toLocaleString("fr-FR", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" }).replace(",", "");
}

// Une instance : réseau bridge, conteneur (et ses snapshots), ports publiés, volume /work.
function infraInstance(root, refs, i, x, r, snaps) {
  const { CW, PILL, MAXPILLS, CH, VH } = INFRA;
  const { PY, BUS, CY, VY } = r;
  const running = i.status === "running";
  const g = svg("g", { class: "inst" + (running ? "" : " stopped") });
  root.append(g);
  // Lien docker exec (clignote à chaque appel MCP).
  const exec = svg("line", { x1: x + 28, y1: BUS, x2: x + 28, y2: CY, class: "lk exec" });
  g.append(exec, jdot(x + 28, BUS, "exec"), jdot(x + 28, CY, "exec"));
  // Conteneur.
  const cx = x + 12, cw = CW - 24;
  const dot = svg("circle", { cx: cx + 16, cy: CY + 20, r: 5, class: "i-dot" });
  const state = running ? "démarrée" : i.status === "exited" ? "arrêtée" : i.status;
  // Snapshots : nombre et date du dernier sur la dernière ligne du conteneur, détail au survol.
  const nsnap = snaps.length, snapTip = nsnap
    ? `${nsnap} snapshot(s) de ${i.name} (images laboxpilot-snap/${i.name}) :\n`
      + snaps.slice(0, 6).map((sn) => `${fmtDate(sn.created)} · ${sn.kind === "auto" ? "auto" : "manuel"}${sn.note ? " · " + sn.note : ""}`).join("\n")
      + (nsnap > 6 ? `\n+ ${nsnap - 6} autres` : "") + "\nGestion : Configuration → Snapshots (vue Instances)"
    : `Aucun snapshot de ${i.name} : un snapshot automatique sera pris avant toute recréation du conteneur`;
  g.append(svg("rect", { x: cx, y: CY, width: cw, height: CH, rx: 8, class: "ctr" },
    svgTip(`Conteneur laboxpilot-${i.name} (${i.image}) : cap_drop ALL, no-new-privileges, utilisateur 1000`)),
  dot, svgText(cx + 28, CY + 25, clip(i.name, 18), "t-b"),
  svgText(cx + cw - 10, CY + 25, state, "t-st " + (running ? "ok" : "warn"), { "text-anchor": "end" }),
  svg("text", { x: cx + 12, y: CY + 45, class: "t-s" }, clip(`${i.distro} · ${i.pids} proc.`, 30),
    i.root ? svg("tspan", { class: "t-root" }, " · root", svgTip("Commandes en root autorisées (console root, exec avec as_root)")) : null,
    i.services ? svg("tspan", { class: "t-svc" }, " · systemctl", svgTip("systemctl actif : services activés démarrés avec le conteneur (lbp-boot, systemctl de remplacement)")) : null,
    i.forward ? svg("tspan", { class: "t-root" }, " · routage IP", svgTip("Routage IP autorisé (net.ipv4.ip_forward=1, NET_ADMIN)")) : null));
  const ram = infraGauge(cx + 12, CY + 68, cw - 24, "RAM"), cpu = infraGauge(cx + 12, CY + 88, cw - 24, "vCPU");
  g.append(ram.g, cpu.g);
  const ports = i.ports || [];
  const cports = [...new Set(ports.map((p) => `${p.container}/${p.proto}`))];
  g.append(svgText(cx + 12, CY + 112, clip(cports.length ? "écoute : " + cports.join(", ") : "aucun port publié", 38), "t-s"));
  g.append(svg("g", { class: "snap-line" + (nsnap ? "" : " none") }, svgTip(snapTip),
    svg("line", { x1: cx + 10, x2: cx + cw - 10, y1: CY + 122, y2: CY + 122, class: "ctr-sep" }),
    svgIcon("camera", cx + 11, CY + 128, 14, "snap-ico"),
    svgText(cx + 31, CY + 140, nsnap ? `${nsnap} snapshot${nsnap > 1 ? "s" : ""}` : "aucun snapshot", nsnap ? "t-snap" : "t-s"),
    nsnap ? svgText(cx + cw - 10, CY + 140, "dernier : " + shortDate(snaps[0].created), "t-s", { "text-anchor": "end" }) : null));
  // Ports publiés : pastilles dans la bande de l'hôte, reliées au conteneur. Sans réseau autorisé,
  // Docker ne les publie pas (réseaux internal) : pastilles éteintes.
  if (ports.length) {
    const pw = 186, px = x + CW - 12 - pw, on = instOnline(i, r.acc);
    const offTip = on ? "" : "\nInopérant : aucun réseau de l'instance n'a accès à Internet (Docker ne publie pas de port sur un réseau internal)";
    const shown = ports.length > MAXPILLS + 1 ? ports.slice(0, MAXPILLS) : ports;
    g.append(svg("line", { x1: px + pw / 2, y1: PY + 20, x2: px + pw / 2, y2: CY, class: "lk port" + (on ? "" : " off") }), jdot(px + pw / 2, CY, "port" + (on ? "" : " off")));
    shown.forEach((p, n) => {
      const wild = isWildcard(p.ip), label = `${hostAddr(p)} → ${p.container}/${p.proto}`;
      g.append(svg("g", { class: "pill" + (wild ? " wild" : "") + (on ? "" : " off") },
        svgTip(`Publié sur l'hôte : ${p.ip}:${p.host} → conteneur ${p.container}/${p.proto}` + (wild ? " (toutes les interfaces : exposé au réseau)" : "") + offTip),
        svg("rect", { x: px, y: PY + n * PILL, width: pw, height: 20, rx: 10 }),
        svgText(px + pw / 2, PY + n * PILL + 14, clip(label, 30), "t-p", { "text-anchor": "middle" })));
    });
    if (shown.length < ports.length) {
      g.append(svg("g", { class: "pill more" + (on ? "" : " off") }, svgTip(ports.slice(MAXPILLS).map((p) => `${hostAddr(p)} → ${p.container}/${p.proto}`).join("\n")),
        svg("rect", { x: px, y: PY + MAXPILLS * PILL, width: pw, height: 20, rx: 10 }),
        svgText(px + pw / 2, PY + MAXPILLS * PILL + 14, `+ ${ports.length - MAXPILLS} autres`, "t-p", { "text-anchor": "middle" })));
    }
  }
  // Volume de travail monté sur /work : NAS (volume Docker nommé) ou dossier (dossier de l'hôte).
  const w = workMount(i), bind = w.type === "bind", ix = x + 30, lx = ix + 23;
  const src = w.source.length > 26 ? "…" + w.source.slice(-25) : w.source; // la fin du chemin est la plus parlante
  g.append(svg("line", { x1: lx, y1: CY + CH + 8, x2: lx, y2: VY - 2, class: "halo" }),
    svg("line", { x1: lx, y1: CY + CH, x2: lx, y2: VY - 2, class: "lk work", "marker-start": "url(#ia-arrow)" }),
    svgText(lx + 8, VY - 8, "/work", "t-work"));
  const vtip = svgTip((bind ? `Dossier de l'hôte ${w.source}` : `Volume Docker ${w.source}${w.reused ? " (repris à la création)" : ""}`)
    + " monté sur /work : seul dossier accessible aux outils MCP, conservé à la recréation du conteneur");
  g.append(svg("g", { class: "vol" + (bind ? " bind" : "") }, vtip,
    svg("rect", { x: ix - 6, y: VY - 2, width: CW - 48, height: VH + 4, class: "vol-hit" }),
    bind ? infraFolder(ix, VY + 2) : infraNAS(ix, VY),
    svgText(ix + 58, VY + 24, bind ? "dossier de l'hôte" : w.reused ? "volume Docker repris" : "volume Docker nommé", "t-b"),
    svgText(ix + 58, VY + 42, src, "t-mono")));
  infraMounts(g, i, x, r);
  const ref = { inst: i, ram, cpu, exec, dot };
  refs.set(i.name, ref);
  paintInfraGauges(ref);
  paintInfraBeat(ref, false);
}

// Couleur du dernier appel MCP sur la pastille du conteneur ; flash : allume brièvement le lien exec.
function paintInfraBeat(ref, flash) {
  const e = beats.last.get(ref.inst.name);
  if (!e) { ref.dot.dataset.kind = ""; return; }
  const kind = beatKind(e);
  ref.dot.dataset.kind = kind;
  if (!flash) return;
  for (const el of [ref.exec, ref.dot]) {
    el.dataset.kind = kind;
    el.classList.add("lit");
    clearTimeout(el._off);
    el._off = setTimeout(() => el.classList.remove("lit"), BEAT_FLASH_MS);
  }
}

async function viewInfra(main) {
  const conn = h("span", { class: "conn", title: "Suivi en direct du journal : schéma redessiné à chaque action sur une instance" });
  const box = h("div", { class: "infra-box" });
  const netPanel = h("section", { class: "net-access" });
  // Panneau Réseaux épinglé (colonne à droite) ou désépinglé : réduit à un onglet vertical, il
  // s'ouvre par-dessus le schéma au survol ou au clic. Même punaise que le menu principal ; état
  // gardé dans le navigateur, le schéma reprend la largeur.
  const rail = h("button", { class: "net-rail", type: "button", title: "Panneau Réseaux (réseaux partagés, accès Internet)",
    "aria-label": "Afficher le panneau Réseaux", onclick: () => wrap.classList.toggle("peek") }, icon("network", 16), h("span", {}, "Réseaux"));
  const wrap = h("div", { class: "infra-wrap" + (netPanelUnpinned() ? " no-side" : "") }, box, netPanel, rail);
  rail.addEventListener("mousemove", () => { if (!rail.dataset.nopeek) wrap.classList.add("peek"); });
  rail.addEventListener("mouseleave", () => { delete rail.dataset.nopeek; }); // juste désépinglé : pas de réouverture sous la souris
  netPanel.addEventListener("mouseleave", (e) => { if (e.relatedTarget !== rail && !rail.contains(e.relatedTarget)) wrap.classList.remove("peek"); });
  const sideBtn = h("button", { class: "small", onclick: () => setSide(wrap.classList.contains("no-side")) }, icon("network", 14), " Réseaux");
  const setSide = (pin) => {
    wrap.classList.toggle("no-side", !pin);
    wrap.classList.remove("peek");
    if (!pin) { rail.dataset.nopeek = "1"; setTimeout(() => { delete rail.dataset.nopeek; }, 800); }
    sideBtn.setAttribute("aria-pressed", String(pin));
    sideBtn.title = pin ? "Désépingler le panneau Réseaux" : "Épingler le panneau Réseaux (réseaux partagés, accès Internet)";
    try { localStorage.setItem(NETPANEL_KEY, pin ? "0" : "1"); } catch { /* stockage indisponible */ }
    sig = ""; // punaise du panneau redessinée dans son nouvel état
    window.dispatchEvent(new Event("resize")); // redessin : nombre de colonnes selon la nouvelle largeur
  };
  sideBtn.setAttribute("aria-pressed", String(!netPanelUnpinned()));
  sideBtn.title = netPanelUnpinned() ? "Épingler le panneau Réseaux (réseaux partagés, accès Internet)" : "Désépingler le panneau Réseaux";
  main.append(h("div", { class: "head" }, h("h1", {}, "Topologie"), h("div", { class: "spacer" }), conn, sideBtn,
    h("button", { class: "small", title: "Télécharger le schéma au format .excalidraw (Excalidraw, Excalicloud)",
      onclick: () => { const el = box.querySelector("svg.infra"); if (el) excalidrawDialog(el); } }, "Exporter en Excalidraw")),
    h("p", { class: "muted hint" }, "Instances, réseaux (propres et partagés), ports publiés vers l'hôte, volumes de travail et snapshots, en direct. Survolez un élément pour le détail."),
    wrap,
    h("div", { class: "infra-legend muted" },
      h("span", {}, h("i", { class: "lg exec" }), "docker exec (clignote à chaque appel MCP)"),
      h("span", {}, h("i", { class: "lg jdot" }), "point de jonction : connexion réseau"),
      h("span", {}, h("i", { class: "lg port" }), "port publié (127.0.0.1 : local seulement)"),
      h("span", {}, h("i", { class: "lg wild" }), "port sur toutes les interfaces"),
      h("span", {}, h("i", { class: "lg work" }), "montage de volume (/work, volumes supplémentaires)"),
      h("span", {}, h("i", { class: "lg nas" }), "volume Docker nommé"),
      h("span", {}, h("i", { class: "lg folder" }), "dossier de l'hôte"),
      h("span", {}, h("i", { class: "lg net" }), "réseau propre à l'instance"),
      h("span", {}, h("i", { class: "lg nat" }), "sortie Internet (NAT) des réseaux autorisés"),
      h("span", {}, h("i", { class: "lg port off" }), "port publié inopérant (aucun réseau autorisé)"),
      h("span", {}, h("i", { class: "lg xnet" }), "réseau partagé, une couleur par réseau")));
  let refs = new Map(), sig = "", hostDrawn = false;
  const newNet = sharedNetForm(() => { sig = ""; return reload(); });
  async function reload() {
    const [items, sl, nets] = await Promise.all([api("GET", "/api/instances"), api("GET", "/api/snapshots").catch(() => null),
      api("GET", "/api/networks").catch(() => null)]);
    // Snapshots par instance, du plus récent au plus ancien.
    const snaps = new Map();
    for (const sn of (sl && sl.snapshots) || []) {
      if (!snaps.has(sn.instance)) snaps.set(sn.instance, []);
      snaps.get(sn.instance).push(sn);
    }
    for (const [, l] of snaps) l.sort((a, b) => new Date(b.created) - new Date(a.created));
    // Redessin complet seulement si la topologie change ; sinon mise à jour en place.
    const s = JSON.stringify(items.map((i) => [i.name, i.status, i.distro, i.image, i.pids, i.root, i.forward, i.memoryMB, i.cpus, i.ports, i.work, i.networks, i.mounts, i.internet,
      (snaps.get(i.name) || []).map((sn) => sn.ref + (sn.note || ""))]))
      + JSON.stringify((nets || []).map((n) => [n.name, n.internet, n.subnet]))
      + (gauges.host ? `${gauges.host.cpus}/${gauges.host.memMB}` : "");
    if (s === sig) return;
    sig = s;
    hostDrawn = !!gauges.host;
    const d = infraDiagram(items, box.clientWidth || 1200, snaps, nets);
    refs = d.refs;
    box.replaceChildren(d.el);
    paintNetAccess(netPanel, items, nets, () => { sig = ""; return reload(); },
      () => pinButton(!wrap.classList.contains("no-side"), "le panneau Réseaux", (pin) => setSide(pin)), newNet);
  }
  await reload();
  if (!main.isConnected) return;
  const again = debounce(() => reload().catch(() => {}), 300);
  timer = setInterval(again, 8000);
  const onResize = debounce(() => { sig = ""; again(); }, 200); // nombre de colonnes selon la largeur
  window.addEventListener("resize", onResize);
  const stopBeats = followBeats(conn, (e) => {
    if (e.tool.startsWith("ui:instance.") || e.tool.startsWith("ui:snapshot.") || e.tool.startsWith("ui:network.")) again();
    else if (isMcpEvent(e)) {
      beats.last.set(e.instance, e);
      const ref = refs.get(e.instance);
      if (ref) paintInfraBeat(ref, true);
    }
  });
  const stopGauges = followGauges(() => {
    for (const [, r] of refs) paintInfraGauges(r);
    if (gauges.host && !hostDrawn) again(); // ressources de l'hôte connues après le premier rendu
  });
  cleanup = () => { stopBeats(); stopGauges(); window.removeEventListener("resize", onResize); };
}

const NETPANEL_KEY = "laboxpilot-topologie-netpanel-unpinned";
function netPanelUnpinned() {
  try {
    const v = localStorage.getItem(NETPANEL_KEY) ?? localStorage.getItem("laboxpilot-infra-netpanel-hidden"); // ancienne clé (vue Infra)
    return v === "1";
  } catch { return false; }
}

// Modèle façon segments NSX : chaque instance a son réseau propre, réservé à elle, seul à pouvoir
// ouvrir l'accès Internet (interdit par défaut). Les réseaux partagés, créés dans la vue Topologie, sont
// toujours internes : ils ne servent qu'aux échanges entre instances (est-ouest).
// Bascule de l'accès Internet (administrateurs) : Docker ne change pas l'option internal d'un
// réseau existant, laBoxPilot le recrée (même plage) et y rattache ses conteneurs à chaud, dans
// l'ordre de leurs adresses. Renvoie vrai si la bascule a eu lieu.
async function askInternet(n, ok, m, acc) {
  const list = m.map((i) => i.name).join(", ") || "aucune instance";
  // Instances dont les ports publiés ne marcheront plus : plus aucun réseau autorisé une fois celui-ci fermé.
  const lost = ok ? m.filter((i) => (i.ports || []).length && ![`laboxpilot-${i.name}`, ...(i.networks || [])].some((x) => x !== n && acc.get(x) === true)) : [];
  const go = await confirmBox(ok ? "Interdire l'accès Internet" : "Autoriser l'accès Internet",
    `${ok ? "Couper" : "Ouvrir"} l'accès Internet du réseau ${n} (instances : ${list}) ? Le réseau est recréé avec la même plage d'adresses, `
    + "ses conteneurs y sont rattachés à chaud (adresses en général conservées) ; les connexions ouvertes sur ce réseau sont coupées.",
    ok ? "Interdire" : "Autoriser",
    lost.length ? { node: h("p", { class: "warn-box" }, `Ports publiés inopérants ensuite pour ${lost.map((i) => i.name).join(", ")} : `
      + "Docker ne publie pas de port sur un réseau sans accès Internet (internal).") } : null);
  if (!go) return false;
  await api("PUT", `/api/networks/${encodeURIComponent(n)}/internet`, { allowed: !ok });
  toast(`${n} : accès Internet ${ok ? "interdit" : "autorisé"}`);
  return true;
}

// shared : réseau partagé, toujours interne ; l'interrupteur ne sert qu'à couper un accès hérité.
function netSwitch(n, ok, known, m, acc, refresh, shared) {
  const locked = shared && !ok;
  const sw = h("button", { class: "switch", role: "switch", "aria-checked": String(ok), "aria-label": `Accès Internet de ${n}`,
    disabled: !me.admin || !known || locked,
    title: locked ? "Réseau partagé : toujours interne (l'accès Internet passe par le réseau propre de chaque instance)"
      : !me.admin ? "Accès Internet : réservé aux administrateurs" : known ? (ok ? "Interdire l'accès Internet" : "Autoriser l'accès Internet") : "État inconnu (Docker n'a pas répondu)",
    onclick: async () => {
      sw.disabled = true;
      try { if (await askInternet(n, ok, m, acc)) { await refresh(); return; } } catch (e) { toast(e.message); }
      sw.disabled = false;
    } }, h("span", { class: "knob" }));
  return sw;
}

const netBadge = (ok, known, shared) => h("span", { class: "badge " + (ok ? (shared ? "warn" : "ok") : known ? "" : "warn"),
  title: ok && shared ? "Accès Internet hérité d'avant les réseaux partagés : à couper" : "" }, ok ? (shared ? "⚠ Internet" : "Internet") : known ? "interne" : "inconnu");

// Formulaire de création d'un réseau partagé (gardé entre deux redessins du panneau).
function sharedNetForm(refresh) {
  const err = h("p", { class: "err hidden" });
  const name = h("input", { placeholder: "nom (ex. back)", maxlength: "32", "aria-label": "Nom du réseau", autocomplete: "off" });
  const subnet = h("input", { placeholder: "sous-réseau facultatif (ex. 10.20.0.0/24)", "aria-label": "Sous-réseau", autocomplete: "off" });
  const prev = h("code", { class: "muted" }, "lbpnet-…");
  name.addEventListener("input", () => { prev.textContent = "lbpnet-" + (name.value.trim() || "…"); });
  const form = h("form", { class: "net-new hidden" },
    h("div", { class: "net-new-line" }, name, prev), subnet,
    h("p", { class: "hint" }, "Toujours interne : échanges entre instances seulement."),
    err,
    h("div", { class: "cfg-actions" },
      h("button", { type: "button", class: "small", onclick: () => { form.classList.add("hidden"); err.classList.add("hidden"); } }, "Annuler"),
      h("button", { type: "submit", class: "small primary" }, "Créer")));
  form.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    err.classList.add("hidden");
    try {
      const n = await api("POST", "/api/networks", { name: name.value.trim(), subnet: subnet.value.trim() });
      toast(`Réseau ${n.name} créé`);
      name.value = subnet.value = ""; prev.textContent = "lbpnet-…";
      form.classList.add("hidden");
      await refresh();
    } catch (e) { err.textContent = e.message; err.classList.remove("hidden"); }
  });
  return { form, open: () => { form.classList.remove("hidden"); name.focus(); } };
}

function paintNetAccess(panel, items, nets, refresh, pinBtn, newNet) {
  const acc = netAccess(items, nets);
  const members = (n) => items.filter((i) => `laboxpilot-${i.name}` === n || (i.networks || []).includes(n));
  // Réseaux partagés : ceux que l'API renvoie, plus ceux reliés à une instance visible (droits).
  const shared = new Map();
  for (const n of nets || []) if (n.shared) shared.set(n.name, n);
  for (const i of items) for (const n of i.networks || []) if (!n.startsWith("laboxpilot-") && !shared.has(n)) shared.set(n, { name: n, shared: true });
  const sharedRows = [...shared.values()].sort((a, b) => a.name.localeCompare(b.name)).map((n) => {
    const ok = acc.get(n.name) === true, known = acc.has(n.name), m = members(n.name);
    const del = n.usable && !m.length ? h("button", { class: "small danger icon-del", title: `Supprimer ${n.name}`, "aria-label": `Supprimer ${n.name}`,
      onclick: async () => {
        if (!(await confirmBox("Supprimer le réseau", `Supprimer le réseau partagé ${n.name} ? Aucune instance n'y est branchée.`, "Supprimer"))) return;
        try { await api("DELETE", `/api/networks/${encodeURIComponent(n.name)}`); toast(`Réseau ${n.name} supprimé`); await refresh(); } catch (e) { toast(e.message); }
      } }, "✕") : null;
    return h("div", { class: "net-acc-row" + (ok ? " legacy" : "") }, netSwitch(n.name, ok, known, m, acc, refresh, true),
      h("span", { class: "net-main" }, h("code", {}, n.name),
        h("span", { class: "hint" }, [n.subnet, m.length ? `instances : ${m.map((i) => i.name).join(", ")}` : "aucune instance branchée"].filter(Boolean).join(" · "))),
      netBadge(ok, known, true), del);
  });
  const own = items.map((i) => `laboxpilot-${i.name}`).sort();
  const ownRows = own.map((n) => {
    const ok = acc.get(n) === true, known = acc.has(n), m = members(n), owner = n.slice("laboxpilot-".length);
    const legacy = m.filter((i) => i.name !== owner);
    return h("div", { class: "net-acc-row" + (legacy.length ? " legacy" : "") }, netSwitch(n, ok, known, m, acc, refresh),
      h("span", { class: "net-main" }, h("code", {}, n),
        h("span", { class: "hint" }, `réseau propre de ${owner}`),
        legacy.length ? h("span", { class: "hint warn-text", title: "Rattachement d'avant les réseaux partagés : il reste actif. Pour relier ces instances, "
          + "créer un réseau partagé, les y brancher, puis décocher ce réseau dans l'onglet Réseaux de leur configuration." },
        `⚠ aussi relié : ${legacy.map((i) => i.name).join(", ")} (hérité)`) : null),
      netBadge(ok, known));
  });
  panel.replaceChildren(h("div", { class: "net-access-head" }, h("h2", {}, "Réseaux"), pinBtn()),
    h("p", { class: "muted hint" }, "Les réseaux partagés relient des instances entre elles et restent internes. L'accès Internet "
      + "(interdit par défaut) s'ouvre sur le réseau propre de chaque instance ; ses ports publiés n'existent qu'à cette condition."),
    h("div", { class: "net-sec-head" }, h("h3", {}, "Réseaux partagés"),
      h("button", { class: "small", onclick: newNet.open, title: "Créer un réseau partagé, auquel brancher des instances" }, "+ Nouveau")),
    newNet.form,
    sharedRows.length ? h("div", { class: "net-acc-list" }, sharedRows)
      : h("p", { class: "muted hint" }, "Aucun réseau partagé. Créez-en un, puis branchez-y des instances (onglet Réseaux de leur configuration)."),
    h("div", { class: "net-sec-head" }, h("h3", {}, "Réseaux propres des instances")),
    h("p", { class: "muted hint" }, "Créé avec l'instance, réservé à elle ; porte son accès Internet (aussi sur sa carte)."),
    ownRows.length ? h("div", { class: "net-acc-list" }, ownRows) : h("p", { class: "muted" }, "Aucune instance."));
}

// --- Export Excalidraw ---------------------------------------------------------------------------
/* Le schéma SVG affiché est converti tel quel en éléments Excalidraw (rectangles, ellipses, textes,
   traits, flèches, tracés simples), avec les couleurs du thème clair (Excalidraw gère lui-même son
   mode sombre). Deux styles : classique (traits nets, Helvetica / Cascadia) ou main levée (traits
   crayonnés, Excalifont). Le fichier .excalidraw s'ouvre dans Excalidraw et s'importe dans
   Excalicloud. Les petites icônes (appareil photo) ne sont pas reprises. */

/* Largeur des textes dans les polices d'Excalidraw 0.18 et non dans celle de l'écran : Excalidraw
   rogne à droite un texte plus large que son élément (Excalifont est bien plus large que la police
   de l'interface). Avance des caractères en 1/1000 em, lue dans les woff2 du paquet
   @excalidraw/excalidraw 0.18.1 : Excalifont (main levée) et Liberation Sans (Helvetica, classique) ;
   Cascadia Code est à chasse fixe (0,586 em). Hors table (flèches, symboles) : 1 em, police de secours. */
const XC_CHARS = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~ ¡¢£¤¥¦§¨©ª«¬®¯°±²³´µ¶·¸¹º»¼½¾¿ÀÁÂÃÄÅÆÇÈÉÊËÌÍÎÏÐÑÒÓÔÕÖ×ØÙÚÛÜÝÞßàáâãäåæçèéêëìíîïðñòóôõö÷øùúûüýþÿ·→←↔«»…–—’‘“”•€œŒ";
const XC_HAND = [400,314,371,783,721,928,718,218,441,402,525,550,257,411,274,561,664,427,700,608,585,618,640,558,636,629,264,298,550,550,550,466,829,676,761,629,780,707,661,780,573,545,569,613,543,766,632,767,698,768,736,622,857,730,592,786,628,564,832,472,589,497,510,670,600,576,555,504,605,537,497,555,567,244,328,533,225,663,526,600,537,539,412,543,553,548,525,693,591,530,572,504,299,544,669,400,290,489,710,0,656,299,0,600,858,422,649,0,650,600,412,550,0,0,600,0,643,200,600,0,422,668,762,762,868,455,676,676,676,676,676,676,1028,629,707,707,707,707,545,545,545,545,815,632,767,767,767,767,767,550,772,730,730,730,730,564,678,573,542,542,542,542,542,542,909,504,551,551,551,551,244,244,244,244,514,526,561,561,561,561,561,550,617,508,508,508,508,522,568,522,200,0,0,0,649,668,709,702,935,304,267,412,428,522,713,920,1210];
const XC_SANS = [278,278,355,556,556,889,667,191,333,333,389,584,278,333,278,278,556,556,556,556,556,556,556,556,556,556,278,278,584,584,584,556,1015,667,667,722,722,667,611,778,722,278,500,667,556,833,722,778,667,778,722,667,611,722,667,944,667,667,611,278,278,278,469,556,333,556,556,500,556,556,278,556,556,222,222,500,222,833,556,556,556,556,333,500,278,556,500,722,500,500,500,334,260,334,584,278,333,556,556,556,556,260,556,333,737,370,556,584,737,552,400,549,333,333,333,576,537,278,333,333,365,556,834,834,834,611,667,667,667,667,667,667,1000,722,667,667,667,667,278,278,278,278,722,722,778,778,778,778,778,584,778,722,722,722,722,667,667,611,556,556,556,556,556,556,889,500,556,556,556,556,278,278,278,278,556,556,556,556,556,556,556,549,611,556,556,556,556,500,556,500,278,1000,1000,1000,556,556,1000,556,1000,222,222,333,333,350,556,944,1000];
const XC_LINE = { 2: 1.15, 3: 1.2, 5: 1.25 }; // hauteur de ligne par police (Helvetica, Cascadia, Excalifont)
function xcTextWidth(text, fam, fs) {
  const t = fam === 5 ? XC_HAND : XC_SANS;
  let u = 0;
  for (const ch of text) {
    if (fam === 3) { u += 586; continue; }
    const k = XC_CHARS.indexOf(ch);
    u += k >= 0 && t[k] ? t[k] : 1000;
  }
  return Math.ceil(u * fs / 1000) + 2;
}
// Texte affiché d'un élément SVG, sans les infobulles (<title>) des tspan.
const svgPlainText = (n) => [...n.childNodes].map((c) => c.nodeType === 3 ? c.data : c.nodeName === "title" ? "" : svgPlainText(c)).join("");

function excalidrawDialog(svgEl) {
  const go = (hand, d) => {
    const doc = excalidrawFromSvg(svgEl, hand);
    const stamp = new Date().toISOString().slice(0, 16).replace(/[-:]/g, "").replace("T", "-");
    const a = h("a", { href: URL.createObjectURL(new Blob([JSON.stringify(doc, null, 1)], { type: "application/vnd.excalidraw+json" })),
      download: `laboxpilot-topologie-${stamp}${hand ? "-main-levee" : ""}.excalidraw` });
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 2000);
    d.close();
  };
  modal("Exporter le schéma en Excalidraw", [
    h("p", {}, "Fichier .excalidraw éditable (formes, textes et liens), à ouvrir dans Excalidraw ou à importer dans Excalicloud."),
    h("p", { class: "hint" }, "Classique : traits nets et police normale. Main levée : traits crayonnés et police manuscrite (Excalifont)."),
  ], (d) => [
    h("button", { onclick: () => d.close() }, "Annuler"),
    h("button", { onclick: () => go(true, d) }, "Main levée"),
    h("button", { class: "primary", onclick: () => go(false, d) }, "Classique"),
  ]);
}

function excalidrawFromSvg(root, hand) {
  const html = document.documentElement, prev = html.dataset.theme;
  html.dataset.theme = "light";
  try { return build(); } finally { if (prev) html.dataset.theme = prev; else delete html.dataset.theme; }

  function build() {
    const cv = document.createElement("canvas");
    cv.width = cv.height = 1;
    const ctx = cv.getContext("2d", { willReadFrequently: true });
    const hex = (v) => v.toString(16).padStart(2, "0");
    // Couleur CSS calculée → #rrggbb composé sur blanc (null : transparent).
    const color = (c, alpha = 1) => {
      if (!c || c === "none" || c === "transparent") return null;
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = "#000"; ctx.fillStyle = c; ctx.globalAlpha = alpha;
      ctx.fillRect(0, 0, 1, 1); ctx.globalAlpha = 1;
      const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
      if (a < 8) return null;
      const k = a / 255, m = (v) => Math.round(v * k + 255 * (1 - k));
      return "#" + hex(m(r)) + hex(m(g)) + hex(m(b));
    };
    let n = 0;
    const rid = () => `lbp-${Date.now().toString(36)}-${(n++).toString(36)}`;
    const rnd = () => Math.floor(Math.random() * 2 ** 31);
    const groups = new Map();
    const els = [];
    const base = (el, type, x, y, w, hgt) => {
      const cs = getComputedStyle(el), op = parseFloat(cs.opacity) || 1;
      const dash = cs.strokeDasharray && cs.strokeDasharray !== "none" ? parseFloat(cs.strokeDasharray) : 0;
      const g = el.closest("g.inst");
      if (g && !groups.has(g)) groups.set(g, rid());
      return {
        id: rid(), type, x, y, width: w, height: hgt, angle: 0,
        strokeColor: color(cs.stroke, (parseFloat(cs.strokeOpacity) || 1) * op) || "transparent",
        backgroundColor: color(cs.fill, (parseFloat(cs.fillOpacity) || 1) * op) || "transparent",
        fillStyle: "solid", strokeWidth: parseFloat(cs.strokeWidth) || 1,
        strokeStyle: !dash ? "solid" : dash <= 3 ? "dotted" : "dashed",
        roughness: hand ? 1 : 0, opacity: 100, groupIds: g ? [groups.get(g)] : [], frameId: null, roundness: null,
        seed: rnd(), version: 1, versionNonce: rnd(), isDeleted: false, boundElements: null,
        updated: Date.now(), link: null, locked: false,
      };
    };
    const num = (el, a) => parseFloat(el.getAttribute(a)) || 0;
    const texts = [];
    // Texte, taille et boîte d'un élément texte, placé selon son ancrage dans la boîte de l'écran b.
    const setText = (e, text, fs, b, anchor) => {
      const w = xcTextWidth(text, e.fontFamily, fs), th = fs * e.lineHeight;
      Object.assign(e, { text, originalText: text, fontSize: fs, width: w, height: th, y: b.y + (b.height - th) / 2,
        x: anchor === "end" ? b.x + b.width - w : anchor === "middle" ? b.x + (b.width - w) / 2 : b.x });
    };
    /* Les polices d'Excalidraw sont plus larges que celle de l'écran (Excalifont surtout) : tout le
       schéma est agrandi (positions et tailles des formes, pas les polices) du rapport largeur
       Excalidraw / largeur écran des textes (9e décile, de 1 à 1,6) ; on dézoome dans Excalidraw. */
    function spread() {
      const r = texts.filter((t) => t.b.width > 20).map((t) => t.e.width / t.b.width).sort((p, q) => p - q);
      const k = Math.min(1.6, Math.max(1, r.length ? r[Math.floor(r.length * 0.9)] : 1));
      if (k === 1) return;
      for (const e of els) {
        e.x *= k; e.y *= k; e.width *= k; e.height *= k;
        if (e.points) e.points = e.points.map(([px, py]) => [px * k, py * k]);
      }
      for (const t of texts) {
        t.b = { x: t.b.x * k, y: t.b.y * k, width: t.b.width * k, height: t.b.height * k };
        setText(t.e, t.e.text, t.fs, t.b, t.anchor);
      }
    }
    /* Ensuite, chaque texte reste dans sa forme
       (carte, barre de réseau...) et ne mord pas sur ses voisins de ligne (textes, jauges). Deux voisins
       qui s'élargissent l'un vers l'autre se partagent l'espace qui les sépare. Trop long : police
       réduite (jusqu'à 60 %), puis texte coupé avec « … ». */
    function fitTexts() {
      const boxes = els.filter((r) => r.type === "rectangle" && r.backgroundColor !== "transparent");
      const inside = (r, x, y) => x > r.x && x < r.x + r.width && y > r.y && y < r.y + r.height;
      const obstacles = texts.map((t) => ({ ...t.b, anchor: t.anchor, t }))
        .concat(boxes.map((r) => ({ x: r.x, y: r.y, width: r.width, height: r.height, anchor: "fixed" })));
      for (const t of texts) {
        const { e, b, anchor } = t, cx = b.x + b.width / 2, cy = b.y + b.height / 2;
        const box = boxes.filter((r) => inside(r, cx, cy)).sort((p, q) => p.width * p.height - q.width * q.height)[0];
        let L = box ? box.x + 6 : -Infinity, R = box ? box.x + box.width - 6 : Infinity;
        for (const o of obstacles) {
          if (o.t === t || inside(o, cx, cy) || o.y > b.y + b.height || o.y + o.height < b.y) continue;
          if (box && !inside(box, o.x + o.width / 2, o.y + o.height / 2)) continue;
          if (o.x >= b.x + b.width - 1) // voisin à droite : fixe s'il commence là, sinon partage
            R = Math.min(R, o.anchor === "start" || o.anchor === "fixed" ? o.x - 6 : (b.x + b.width + o.x) / 2 - 3);
          else if (o.x + o.width <= b.x + 1)
            L = Math.max(L, o.anchor === "end" || o.anchor === "fixed" ? o.x + o.width + 6 : (o.x + o.width + b.x) / 2 + 3);
        }
        const room = anchor === "end" ? b.x + b.width - L : anchor === "middle" ? 2 * Math.min(cx - L, R - cx) : R - b.x;
        if (!(e.width > room) || room <= 0) continue;
        const fs0 = e.fontSize;
        setText(e, e.text, Math.max(Math.ceil(fs0 * 0.6 * 2) / 2, Math.floor(fs0 * room / e.width * 2) / 2), b, anchor);
        for (let txt = e.text; e.width > room && txt.length > 2;) {
          txt = txt.slice(0, -1).trimEnd();
          setText(e, txt + "…", e.fontSize, b, anchor);
        }
      }
    }
    const linear = (e, pts) => Object.assign(e, {
      points: pts, lastCommittedPoint: null, startBinding: null, endBinding: null, startArrowhead: null, endArrowhead: null,
    });
    // Tracé SVG simple (M L H V Z, arcs ramenés à leur extrémité) → points absolus.
    const pathPoints = (d) => {
      const t = d.match(/[MmLlHhVvZzAa]|-?\d*\.?\d+(?:e-?\d+)?/g) || [];
      const pts = [];
      let x = 0, y = 0, cmd = "", i = 0, closed = false;
      const nx = () => parseFloat(t[i++]);
      while (i < t.length) {
        if (/[a-z]/i.test(t[i])) cmd = t[i++];
        switch (cmd) {
          case "M": x = nx(); y = nx(); pts.push([x, y]); cmd = "L"; break;
          case "m": x += nx(); y += nx(); pts.push([x, y]); cmd = "l"; break;
          case "L": x = nx(); y = nx(); pts.push([x, y]); break;
          case "l": x += nx(); y += nx(); pts.push([x, y]); break;
          case "H": x = nx(); pts.push([x, y]); break;
          case "h": x += nx(); pts.push([x, y]); break;
          case "V": y = nx(); pts.push([x, y]); break;
          case "v": y += nx(); pts.push([x, y]); break;
          case "A": i += 5; x = nx(); y = nx(); pts.push([x, y]); break;
          case "a": i += 5; x += nx(); y += nx(); pts.push([x, y]); break;
          case "Z": case "z": closed = true; if (pts.length) pts.push([...pts[0]]); break;
          default: i++;
        }
      }
      return { pts, closed };
    };
    for (const el of root.querySelectorAll("rect, line, circle, ellipse, path, text")) {
      if (el.closest("defs, title") || el.ownerSVGElement !== root || el.classList.contains("halo")) continue;
      const tag = el.tagName;
      if (tag === "rect") {
        const e = base(el, "rectangle", num(el, "x"), num(el, "y"), num(el, "width"), num(el, "height"));
        if (e.strokeColor === "transparent" && e.backgroundColor === "transparent") continue;
        if (num(el, "rx") > 0) e.roundness = { type: 3 };
        els.push(e);
      } else if (tag === "circle" || tag === "ellipse") {
        const rx = tag === "circle" ? num(el, "r") : num(el, "rx"), ry = tag === "circle" ? rx : num(el, "ry");
        els.push(base(el, "ellipse", num(el, "cx") - rx, num(el, "cy") - ry, 2 * rx, 2 * ry));
      } else if (tag === "line") {
        const x1 = num(el, "x1"), y1 = num(el, "y1"), dx = num(el, "x2") - x1, dy = num(el, "y2") - y1;
        const arrow = el.hasAttribute("marker-end") || el.hasAttribute("marker-start");
        const e = linear(base(el, arrow ? "arrow" : "line", x1, y1, Math.abs(dx), Math.abs(dy)), [[0, 0], [dx, dy]]);
        e.backgroundColor = "transparent";
        if (el.hasAttribute("marker-end")) e.endArrowhead = "triangle";
        if (el.hasAttribute("marker-start")) e.startArrowhead = "triangle";
        els.push(e);
      } else if (tag === "path") {
        const { pts, closed } = pathPoints(el.getAttribute("d") || "");
        if (pts.length < 2) continue;
        const [ox, oy] = pts[0], xs = pts.map((p) => p[0]), ys = pts.map((p) => p[1]);
        const e = linear(base(el, "line", ox, oy, Math.max(...xs) - Math.min(...xs), Math.max(...ys) - Math.min(...ys)),
          pts.map(([px, py]) => [px - ox, py - oy]));
        if (!closed) e.backgroundColor = "transparent";
        els.push(e);
      } else if (tag === "text") {
        const text = svgPlainText(el);
        if (!text.trim()) continue;
        // Boîte recalculée pour la police d'Excalidraw, ancrée comme à l'écran (début, milieu, fin) ;
        // schéma ensuite agrandi et texte ajusté à la place disponible (spread, fitTexts).
        const bb = el.getBBox(), b = { x: bb.x, y: bb.y, width: bb.width, height: bb.height };
        const cs = getComputedStyle(el), fam = hand ? 5 : /mono/i.test(cs.fontFamily) ? 3 : 2;
        const anchor = cs.textAnchor === "end" || cs.textAnchor === "middle" ? cs.textAnchor : "start";
        const e = base(el, "text", b.x, b.y, b.width, b.height);
        Object.assign(e, {
          strokeColor: e.backgroundColor === "transparent" ? "#1e1e1e" : e.backgroundColor, backgroundColor: "transparent", strokeStyle: "solid",
          fontFamily: fam, textAlign: anchor === "end" ? "right" : anchor === "middle" ? "center" : "left",
          verticalAlign: "top", containerId: null, autoResize: true, lineHeight: XC_LINE[fam],
        });
        setText(e, text, parseFloat(cs.fontSize) || 12, b, anchor);
        texts.push({ e, b, anchor, fs: e.fontSize });
        els.push(e);
      }
    }
    spread();
    fitTexts();
    return { type: "excalidraw", version: 2, source: location.origin, elements: els,
      // Ouverture à 120 % (souhait Cédric) : schéma placé à l'origine, vue calée en haut à gauche.
      appState: { viewBackgroundColor: "#ffffff", gridSize: null, zoom: { value: 1.2 }, scrollX: 0, scrollY: 0 }, files: {} };
  }
}

// --- docker-compose et Dockerfile équivalents -------------------------------------------------
/* À la demande, par le bouton « Compose » de chaque carte : deux onglets.
   Compose : le fichier docker compose équivalent (généré côté serveur à partir de la même
   description que le conteneur créé). Dockerfile : brouillon autonome pour reconstruire l'image à
   la main (image amont, paquets de l'image et ajoutés, systemctl et lbp-boot, comptes, services,
   fichiers modifiés en commentaires), demandé au serveur à l'ouverture de l'onglet : le conteneur
   démarré est inspecté en agent, sans rien modifier. */

function composeDialog(i, tab = "compose") {
  const nav = h("nav", { class: "tabs", role: "tablist" });
  const panel = h("div", { class: "compose-panel" });
  const files = {
    compose: { label: "Compose", file: `compose.${i.name}.yaml`, text: i.compose || "",
      hint: "Généré à partir de la configuration réelle du conteneur. Lecture seule : laBoxPilot ne s'en sert pas pour créer l'instance." },
    dockerfile: { label: "Dockerfile", file: `Dockerfile.${i.name}`, text: null, notes: [], live: false, error: "",
      hint: "Brouillon pour reconstruire l'image à la main, sans contexte de build (docker build - < Dockerfile). Les fichiers modifiés sont listés en commentaires. Ressources, réseaux, volumes et ports publiés restent dans le Compose." },
  };
  const loadDockerfile = async () => {
    const f = files.dockerfile;
    f.text = null; f.error = "";
    paint();
    try {
      const r = await api("GET", `/api/instances/${encodeURIComponent(i.name)}/dockerfile`);
      Object.assign(f, { text: r.dockerfile, notes: r.notes || [], live: r.live });
    } catch (e) { f.error = e.message; }
    if (tab === "dockerfile") paint();
  };
  function paint() {
    nav.replaceChildren(...Object.entries(files).map(([id, f]) => h("button", {
      role: "tab", "aria-selected": String(tab === id), class: tab === id ? "on" : "",
      onclick: () => { tab = id; if (id === "dockerfile" && files.dockerfile.text === null && !files.dockerfile.error) loadDockerfile(); else paint(); },
    }, icon("filecode", 16), h("span", {}, f.label))));
    const f = files[tab];
    const kids = [h("p", { class: "hint" }, f.hint)];
    if (f.error) kids.push(h("div", { class: "banner bad" }, f.error));
    else if (f.text === null) kids.push(h("p", { class: "hint" }, "Inspection du conteneur…"));
    else {
      for (const n of f.notes || []) kids.push(h("p", { class: "warn-box" }, n));
      kids.push(h("pre", { class: "compose" }, f.text));
    }
    panel.replaceChildren(...kids);
    copyBtn.disabled = dlBtn.disabled = !f.text;
    reloadBtn.hidden = tab !== "dockerfile";
  }
  const current = () => files[tab];
  const copyBtn = h("button", { onclick: () => copy(current().text) }, "Copier");
  const dlBtn = h("button", { onclick: () => {
    const f = current();
    const a = h("a", { href: URL.createObjectURL(new Blob([f.text], { type: "text/plain" })), download: f.file });
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 2000);
  } }, "Télécharger");
  const reloadBtn = h("button", { title: "Inspecter à nouveau le conteneur", onclick: () => loadDockerfile() }, "Actualiser");
  const dlg = modal(h("span", {}, "Équivalents de ", h("span", { class: "mono" }, i.name)), [nav, panel], (d) => [
    reloadBtn, copyBtn, dlBtn,
    h("button", { class: "primary", onclick: () => d.close() }, "Fermer"),
  ]);
  dlg.classList.add("compose-dialog");
  if (tab === "dockerfile") loadDockerfile(); else paint();
}

// Interrupteurs « Root » et « Forward » de la carte (administrateurs), alignés sur les jauges (même
// grille : icône + libellé, puis l'interrupteur et l'état). Même confirmation que les onglets de la
// configuration : le changement peut recréer le conteneur (snapshot automatique avant).
function switchLine(o) {
  const sw = h("button", { class: "switch", role: "switch", "aria-checked": String(o.on), "aria-label": o.aria, title: o.title, disabled: !!o.disabled,
    onclick: async () => {
      sw.disabled = true;
      try {
        const v = await o.toggle();
        if (v) { toast(o.done(v)); o.reload(); return; }
      } catch (e) { toast(e.message); }
      sw.disabled = false;
    } }, h("span", { class: "knob" }));
  const [yes, no] = o.states || ["autorisé", "refusé"];
  return h("div", { class: "g-row sw-row" + (o.cls ? " " + o.cls : ""), title: o.tip },
    h("span", { class: "g-label" }, icon(o.icon, 16), h("span", {}, o.label)),
    h("span", { class: "sw-ctl" }, sw, h("span", { class: "sw-state" + (o.on ? " on" : "") }, o.on ? yes : no),
      o.info ? h("button", { class: "info-btn", title: o.infoTitle || "À quoi ça sert", "aria-label": o.infoTitle || "À quoi ça sert", onclick: o.info }, icon("info", 15)) : null));
}

function rootLine(i, reload) {
  return switchLine({ label: "Root", icon: "shield", on: !!i.root, reload, aria: `Accès root de ${i.name}`,
    title: i.root ? "Retirer l'accès root" : "Autoriser l'accès root" + (i.rootCaps ? "" : " (recrée le conteneur)"),
    tip: "Commandes en root par la console root ou l'outil exec avec as_root, chacune journalisée",
    toggle: () => setRoot(i), done: (v) => `${i.name} : accès root ${v.root ? "autorisé" : "retiré"}` });
}

// systemctl (services au démarrage) : lbp-boot + systemctl de remplacement. Jamais grisé : s'il manque
// dans le conteneur, laBoxPilot l'installe à l'activation (commandes montrées avant). (i) : explication.
function servicesLine(i, reload) {
  return switchLine({ label: "systemctl", icon: "layers", on: !!i.services, reload, cls: "svc-row", states: ["actif", "coupé"],
    aria: `systemctl (services au démarrage) de ${i.name}`,
    title: (i.services ? "Couper" : "Activer") + " systemctl : services activés démarrés avec le conteneur (recrée le conteneur)",
    info: () => servicesInfo(i), infoTitle: "systemctl : ce que fait l'interrupteur",
    toggle: () => setServices(i), done: (v) => `${i.name} : systemctl ${v.services ? "activé" : "coupé"}` });
}

function forwardLine(i, reload) {
  return switchLine({ label: "Forward", icon: "route", on: !!i.forward, reload, aria: `Routage IP de ${i.name}`,
    title: (i.forward ? "Interdire" : "Autoriser") + " le routage IP (recrée le conteneur)",
    tip: "Routage IP (net.ipv4.ip_forward=1, capacités NET_ADMIN et NET_RAW) : instance routeur, pare-feu ou passerelle",
    toggle: () => setForward(i), done: (v) => `${i.name} : routage IP ${v.forward ? "autorisé" : "interdit"}` });
}

// Interrupteur « accès Internet » de la carte (administrateurs) : celui du réseau propre de
// l'instance, le seul qui puisse sortir (les réseaux partagés restent internes).
function internetLine(i, reload) {
  const n = `laboxpilot-${i.name}`, acc = new Map(Object.entries(i.internet || {}));
  const ok = acc.get(n) === true, known = acc.has(n);
  const sw = h("button", { class: "switch", role: "switch", "aria-checked": String(ok), "aria-label": `Accès Internet de ${i.name}`,
    disabled: !known, title: known ? (ok ? "Interdire l'accès Internet" : "Autoriser l'accès Internet") : "État inconnu (Docker n'a pas répondu)",
    onclick: async () => {
      sw.disabled = true;
      try { if (await askInternet(n, ok, [i], acc)) { reload(); return; } } catch (e) { toast(e.message); }
      sw.disabled = false;
    } }, h("span", { class: "knob" }));
  return h("div", { class: "g-row sw-row inet-row", title: `Accès Internet par le réseau propre ${n} (NAT de l'hôte) ; aussi dans la vue Topologie` },
    h("span", { class: "g-label" }, icon("globe", 16), h("span", {}, "Internet")),
    h("span", { class: "sw-ctl" }, sw, h("span", { class: "sw-state" + (ok ? " ok" : "") }, ok ? "autorisé" : known ? "interdit" : "inconnu")));
}

function instanceCard(i, reload) {
  const act = (fn, msg) => async () => {
    try { await fn(); if (msg) toast(msg); } catch (e) { toast(e.message); }
    reload();
  };
  const running = i.status === "running";
  const nets = i.networks || [];
  return h("div", { class: "card inst" },
    h("h3", {}, h("span", { class: "dot " + i.status }), i.name,
      h("span", { class: "badge " + (running ? "ok" : "warn") }, running ? "démarrée" : i.status === "exited" ? "arrêtée" : i.status),
      beatEl(i.name),
      h("button", { class: "icon-btn cfg-btn", title: "Configuration de l'instance", "aria-label": `Configuration de ${i.name}`,
        onclick: () => configDialog(i, reload) }, icon("settings", 18))),
    i.description ? h("p", { class: "muted" }, i.description) : null,
    h("div", { class: "meta" }, h("span", {}, i.distro), h("span", {}, `${i.pids} proc.`), i.owner ? null : h("span", {}, "créée en CLI")),
    gaugesEl(i),
    me.admin ? rootLine(i, reload) : null,
    me.admin ? servicesLine(i, reload) : null,
    me.admin ? forwardLine(i, reload) : null,
    me.admin ? internetLine(i, reload) : null,
    workLine(i),
    h("div", { class: "meta" }, i.tools.map((t) => h("span", { class: "badge acc" }, t)),
      i.root && !me.admin ? h("span", { class: "badge bad", title: "Commandes en root autorisées (console root, exec avec as_root)" }, "accès root") : null),
    i.ports && i.ports.length ? h("div", { class: "meta ports" }, i.ports.map((p) => h("span", {
      class: "badge port" + (isWildcard(p.ip) ? " open" : ""),
      title: `Publié sur l'hôte : ${p.ip}:${p.host} → conteneur ${p.container}/${p.proto}` + (isWildcard(p.ip) ? " (toutes les interfaces)" : ""),
    }, `${hostAddr(p)} → ${p.container}/${p.proto}`))) : null,
    nets.length ? h("div", { class: "meta nets" }, nets.map((n) => h("span", {
      class: "badge net" + (n.startsWith("laboxpilot-") ? " legacy" : ""),
      title: n.startsWith("laboxpilot-") ? `Rattachement hérité au réseau propre de ${n.slice(11)} : à remplacer par un réseau partagé` : `Branché aussi sur le réseau partagé ${n}`,
    }, (n.startsWith("laboxpilot-") ? "⚠ " : "⇄ ") + n))) : null,
    // Première ligne : boutons qui ouvrent une fenêtre (même taille, icône), Configuration en avant.
    h("div", { class: "actions win-actions" },
      h("button", { class: "primary win-btn", title: "Ports, volumes, réseaux, ressources, accès root, routage IP", onclick: () => configDialog(i, reload) },
        icon("sliders", 16), "Configuration"),
      h("button", { class: "win-btn", title: "Voir le docker-compose et le Dockerfile équivalents", onclick: () => composeDialog(i) }, icon("filecode", 16), "Compose"),
      h("button", { class: "win-btn", title: "Connecter un assistant : configurer un client MCP (Claude, ChatGPT…)", onclick: () => connectDialog(i) }, icon("bot", 16), "Assistant")),
    // Seconde ligne : actions directes sur l'instance.
    h("div", { class: "actions" },
      me.console && running ? h("button", { class: "small", onclick: () => go(`/console/${i.name}`) }, "Console") : null,
      me.console && running && i.root ? h("button", { class: "small", onclick: () => go(`/console/${i.name}?root=1`) }, "Console root") : null,
      // Alimentation et suppression : boutons icône à droite. Power vert = démarrée (rouge au survol :
      // arrêter), gris = arrêtée (vert au survol : démarrer).
      h("span", { class: "pwr-group" },
      running ? h("button", { class: "icon-btn pwr on", title: "Démarrée : cliquer pour arrêter", "aria-label": `Arrêter ${i.name}`,
        onclick: async () => {
          if (await confirmBox("Arrêter l'instance", `Voulez-vous vraiment arrêter l'instance « ${i.name} » ? Ses processus et ses consoles ouvertes sont coupés ; /work et la configuration sont conservés.`, "Arrêter"))
            act(() => api("POST", `/api/instances/${i.name}/stop`), "Instance arrêtée")();
        } }, icon("power", 18))
        : h("button", { class: "icon-btn pwr", title: "Arrêtée : cliquer pour démarrer", "aria-label": `Démarrer ${i.name}`,
          onclick: act(() => api("POST", `/api/instances/${i.name}/start`), "Instance démarrée") }, icon("power", 18)),
      h("button", { class: "icon-btn danger del", title: "Supprimer l'instance", "aria-label": `Supprimer ${i.name}`, onclick: async () => {
        const purge = h("input", { type: "checkbox" });
        const ok = await confirmBox(`Supprimer « ${i.name} » ?`, "Le conteneur et son réseau seront supprimés.", "Supprimer",
          { node: h("label", { class: "inline" }, purge, "Purger : supprimer aussi /work, les volumes laboxpilot-<nom>-… et les snapshots de l'instance (irréversible)") });
        if (ok) act(() => api("DELETE", `/api/instances/${i.name}${purge.checked ? "?purge=1" : ""}`), "Instance supprimée")();
      } }, icon("trash", 17)))));
}

// --- Configuration d'une instance (fenêtre modale à onglets) ----------------------------------
/* Sur le modèle des Paramètres d'upandown et d'Excalicloud : en-tête, onglets à icône, corps
   défilant. Chaque onglet applique ses changements lui-même ; la fenêtre reste ouverte et se
   met à jour avec l'instance renvoyée par le serveur. */

const CFG_TABS = [
  { id: "general", label: "Général", icon: "info" },
  { id: "resources", label: "Ressources", icon: "chip" },
  { id: "work", label: "Volumes", icon: "disk" },
  { id: "ports", label: "Ports", icon: "plug" },
  { id: "networks", label: "Réseaux", icon: "network" },
  { id: "snapshots", label: "Snapshots", icon: "camera" },
  { id: "root", label: "Accès root", icon: "shield", admin: true },
  { id: "forward", label: "Routage IP", icon: "route", admin: true },
];

function configDialog(i0, reload, tab = "general") {
  let inst = i0;
  const dlg = h("dialog", { class: "settings cfg-dialog", "aria-label": `Configuration de ${inst.name}` });
  const title = h("h2", {});
  const nav = h("nav", { class: "tabs", role: "tablist" });
  const msg = h("div", { class: "cfg-msg", hidden: true, onclick: () => { msg.hidden = true; } });
  const body = h("div", { class: "settings-body" });
  const ctx = {
    get inst() { return inst; },
    error(e) { msg.className = "cfg-msg error"; msg.textContent = e; msg.hidden = false; },
    notice(t) { msg.className = "cfg-msg notice"; msg.textContent = t; msg.hidden = false; },
    clear() { msg.hidden = true; },
    // Instance renvoyée par le serveur après un changement : vue rafraîchie, cartes rechargées.
    updated(v, t) { inst = v; reload(); paint(); if (t) ctx.notice(t); },
    // Autre changement (instance clonée...) : cartes rechargées seulement.
    refresh() { reload(); },
  };
  function paint() {
    title.replaceChildren("Configuration de ", h("span", { class: "mono" }, inst.name));
    nav.replaceChildren(...CFG_TABS.filter((t) => !t.admin || me.admin).map((t) => h("button", {
      role: "tab", "aria-selected": String(tab === t.id), class: tab === t.id ? "on" : "",
      onclick: () => { tab = t.id; ctx.clear(); paint(); },
    }, icon(t.icon, 16), h("span", {}, t.label))));
    body.replaceChildren(CFG_RENDER[tab](ctx));
  }
  dlg.append(
    h("div", { class: "dh" }, title, h("button", { class: "icon-btn", onclick: () => dlg.close(), "aria-label": "Fermer", title: "Fermer (Échap)" }, "✕")),
    nav, msg, body);
  dlg.addEventListener("close", () => dlg.remove());
  document.body.append(dlg);
  paint();
  dlg.showModal();
  return dlg;
}

// Champ numérique d'une ressource (mémoire, vCPU, processus) avec ses bornes.
function resInput(value, min, max, step, label) {
  return h("input", { type: "number", class: "res-in", value: String(value), min: String(min), max: String(max), step: String(step), "aria-label": label });
}

function kv(rows) {
  return h("dl", { class: "kv" }, rows.filter(Boolean).map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));
}
const cfgSection = (title, ...kids) => h("section", { class: "cfg-sec" }, h("h4", {}, title), kids);

const CFG_RENDER = {
  general(ctx) {
    const i = ctx.inst, running = i.status === "running";
    return h("div", {},
      kv([
        ["Nom", h("code", {}, i.name)],
        ["Description", descEditor(ctx)],
        ["État", h("span", { class: "badge " + (running ? "ok" : "warn") }, running ? "démarrée" : i.status === "exited" ? "arrêtée" : i.status)],
        ["Distribution", i.distro],
        ["Image", h("code", {}, i.image)],
        ["Conteneur", h("code", {}, `laboxpilot-${i.name}`)],
        ["Propriétaire", i.owner ? h("code", {}, i.owner) : h("span", { class: "muted" }, "aucun (créée en CLI, administrateurs seulement)")],
        ["Créée le", fmtDate(i.created)],
        ["Point d'entrée MCP", h("code", { class: "wrap" }, mcpURL(i.name))],
        ["Outils MCP", h("span", { class: "meta-badges" }, i.tools.map((t) => h("span", { class: "badge acc" }, t)))],
        ["Services", i.systemctl ? [h("code", {}, "systemctl"), h("span", { class: "muted" }, ` · ${i.systemctl}`)]
          : h("span", { class: "muted" }, i.status === "running" || i.status === "exited" ? "pas de systemctl de remplacement dans l'image" : "inconnu")],
        ["Paquets de base", (i.packages || []).length
          ? h("span", { class: "meta-badges" }, i.packages.map((p) => h("span", { class: "badge" }, p)))
          : h("span", { class: "muted" }, "non déclarés par l'image")],
      ]),
      h("p", { class: "hint" }, "Conteneur durci : sans capacités (sauf accès root), no-new-privileges, utilisateur agent (uid 1000), fichiers dans /work."),
      i.systemctl ? h("p", { class: "hint" }, !i.rootCaps
        ? "Services : « systemctl » demande l'accès root (installation et démarrage des services des paquets)."
        : "Services : « systemctl start | stop | enable <service> » en root lit les unit files des paquets (pas de vrai systemd). "
          + (i.boot ? "Les services activés (enable) sont relancés à chaque démarrage du conteneur et arrêtés proprement à son arrêt."
            : "Ce conteneur a été créé avant la relance automatique : les services activés ne repartent pas au démarrage tant qu'il n'est pas recréé (changement de ports, par exemple).")) : null);
  },

  // Ressources modifiables à chaud (docker update), dans les bornes de Paramètres › Général.
  resources(ctx) {
    const i = ctx.inst, L = me.limits, u = gauges.usage.get(i.name), running = i.status === "running";
    const used = (v, fmt) => (running && v != null ? `${fmt(v)} utilisés` : running ? "mesure en cours" : "instance arrêtée");
    const host = gauges.host;
    const mem = resInput(i.memoryMB, L.minMemoryMB, L.maxMemoryMB, 256, "Mémoire (Mo)");
    const cpus = resInput(i.cpus, L.minCPUs, L.maxCPUs, 0.5, "vCPU");
    const pids = resInput(i.pids, L.minPids, L.maxPids, 32, "Processus max");
    const save = h("button", { class: "primary", onclick: async () => {
      ctx.clear();
      save.disabled = true;
      try {
        ctx.updated(await api("PUT", `/api/instances/${i.name}/resources`, { memoryMB: +mem.value, cpus: +cpus.value, pids: +pids.value }),
          "Ressources appliquées à chaud, sans redémarrage.");
      } catch (e) { ctx.error(e.message); }
      save.disabled = false;
    } }, "Appliquer");
    return h("div", {},
      kv([
        ["Mémoire", [mem, " Mo", h("span", { class: "muted" }, ` · ${used(u && u.memMB, fmtMB)}`)]],
        ["vCPU", [cpus, h("span", { class: "muted" }, ` · ${used(u && u.cpus, fmtCPU)}`)]],
        ["Processus max", pids],
        ["Bornes", `${fmtMB(L.minMemoryMB)} à ${fmtMB(L.maxMemoryMB)} · ${fmtCPU(L.minCPUs)} à ${fmtCPU(L.maxCPUs)} vCPU · ${L.minPids} à ${L.maxPids} processus`],
        host ? ["Hôte Docker", `${fmtMB(host.memMB)}, ${host.cpus} vCPU`] : null,
      ]),
      h("p", { class: "hint" }, "Limites du conteneur (deploy.resources.limits du compose) appliquées à chaud par docker update : ni recréation ni redémarrage. "
        + "Docker refuse une mémoire inférieure à ce que l'instance utilise déjà. Maximums réglés par un administrateur dans Paramètres › Général. "
        + "L'usage vient de la dernière mesure des jauges."),
      h("div", { class: "cfg-actions" }, save));
  },

  work(ctx) {
    const i = ctx.inst, w = workMount(i), bind = w.type === "bind";
    return h("div", {}, cfgSection("Volume de travail /work",
      kv([
        ["Point de montage", h("code", {}, "/work")],
        ["Type", bind ? "Dossier de l'hôte (bind)" : w.reused ? "Volume Docker repris" : "Volume Docker nommé"],
        ["Source", h("code", { class: "wrap" }, w.source)],
      ]),
      h("p", { class: "hint" }, "Seul dossier accessible aux outils MCP. Il est conservé quand le conteneur est recréé (ports, accès root, restauration), et n'est pas compris dans les snapshots. "
        + (bind ? "Un dossier de l'hôte n'est jamais effacé, même avec la purge à la suppression." : "La purge à la suppression de l'instance efface ce volume.")),
      h("p", { class: "hint" }, "Le volume de /work est choisi à la création de l'instance.")),
      cfgSection("Volumes supplémentaires", mountsEditor(ctx)));
  },

  ports(ctx) {
    const i = ctx.inst;
    if (!me.admin) {
      return h("div", {},
        (i.ports || []).length ? h("ul", { class: "plain" }, i.ports.map((p) => h("li", {}, h("code", {}, `${hostAddr(p)} → ${p.container}/${p.proto}`))))
          : h("p", { class: "muted" }, "Aucun port publié sur l'hôte."),
        h("p", { class: "hint" }, "La publication de ports est réservée aux administrateurs."));
    }
    return portsEditor(ctx);
  },

  networks(ctx) { return networksEditor(ctx); },

  snapshots(ctx) { return snapshotsEditor(ctx); },

  root(ctx) {
    const i = ctx.inst;
    const btn = h("button", { class: i.root ? "danger" : "primary", onclick: async () => {
      btn.disabled = true;
      try {
        const v = await setRoot(i);
        if (v) ctx.updated(v, v.root ? "Accès root autorisé." : "Accès root retiré.");
      } catch (e) { ctx.error(e.message); }
      btn.disabled = false;
    } }, i.root ? "Retirer l'accès root" : "Autoriser l'accès root");
    return h("div", {},
      kv([
        ["État", i.root ? h("span", { class: "badge bad" }, "autorisé") : h("span", { class: "badge" }, "refusé")],
        ["Capacités du conteneur", i.rootCaps ? h("code", { class: "wrap" }, "CHOWN DAC_OVERRIDE FOWNER FSETID SETUID SETGID SETFCAP KILL AUDIT_WRITE") : "aucune"],
      ]),
      h("p", { class: "hint" }, "Commandes en root par la console root ou l'outil exec avec as_root, chacune journalisée. L'utilisateur agent reste sans privilèges "
        + "et no-new-privileges reste en place (sudo et setuid n'élèvent pas les droits)."),
      !i.root && !i.rootCaps ? h("p", { class: "warn-box" }, "L'activation recrée le conteneur à partir d'un snapshot automatique : /work, paquets installés et /home/agent sont conservés ; les processus et les consoles ouvertes sont coupés.") : null,
      h("div", { class: "cfg-actions" }, btn),
      servicesSection(ctx));
  },
  forward(ctx) {
    const i = ctx.inst;
    const btn = h("button", { class: i.forward ? "danger" : "primary", onclick: async () => {
      btn.disabled = true;
      try {
        const v = await setForward(i);
        if (v) ctx.updated(v, v.forward ? "Routage IP autorisé." : "Routage IP interdit.");
      } catch (e) { ctx.error(e.message); }
      btn.disabled = false;
    } }, i.forward ? "Interdire le routage IP" : "Autoriser le routage IP");
    return h("div", {},
      kv([
        ["État", i.forward ? h("span", { class: "badge bad" }, "autorisé") : h("span", { class: "badge" }, "interdit")],
        ["Sysctl", i.forward ? h("code", {}, "net.ipv4.ip_forward=1") : "aucun"],
        ["Capacités réseau", i.forward ? h("code", {}, "NET_ADMIN NET_RAW") : "aucune"],
      ]),
      h("p", { class: "hint" }, "Pour une instance routeur, pare-feu ou passerelle (edge) entre ses réseaux. Les capacités ne servent qu'aux commandes root "
        + "(iptables/nftables, ip route) : l'accès root est aussi nécessaire pour configurer. Un reverse proxy (Traefik, nginx) n'en a pas besoin."),
      h("p", { class: "hint" }, "Les autres instances gardent la passerelle Docker de leur réseau comme route par défaut."),
      h("p", { class: "warn-box" }, "Changer ce réglage recrée le conteneur à partir d'un snapshot automatique : /work, paquets installés et /home/agent sont conservés ; les processus et les consoles ouvertes sont coupés."),
      h("div", { class: "cfg-actions" }, btn));
  },
};

// Fenêtre (i) de systemctl : à quoi ça sert, ce que fait l'activation, état de l'instance.
function servicesInfo(i) {
  modal("systemctl dans les instances", [
    h("p", {}, "Un conteneur n'a pas de systemd : « systemctl start », « systemctl enable » et le démarrage automatique des services "
      + "installés par les paquets (nginx, postgresql, ssh…) ne marchent pas. laBoxPilot utilise à la place docker-systemctl-replacement "
      + "(script Python de Guido U. Draheim, EUPL-1.2) : il lit les unit files systemd des paquets et lance les services lui-même."),
    h("h3", {}, "À l'activation"),
    h("ol", {},
      h("li", {}, "laBoxPilot lit /etc/os-release du conteneur pour connaître la distribution."),
      h("li", {}, "Si systemctl de remplacement ou lbp-boot manquent, il les installe en root : python3 par le gestionnaire de paquets "
        + "(apt, dnf/yum, zypper, pacman), systemctl3.py vérifié par sha256 en /usr/bin/systemctl, lbp-boot en /usr/local/sbin. "
        + "Les commandes exactes et l'équivalent Dockerfile sont affichés avant confirmation. Il faut l'accès Internet de l'instance pour les paquets."),
      h("li", {}, "Le conteneur est recréé (snapshot automatique avant) avec lbp-boot en root comme processus principal : au démarrage, "
        + "il lance « systemctl default » (services activés par systemctl enable) et les arrête proprement à l'arrêt.")),
    h("p", {}, "Le conteneur reçoit les capacités root nécessaires, mais les commandes root restent soumises à l'interrupteur Root."),
    h("h3", {}, "À la coupure"),
    h("p", {}, "Conteneur recréé en simple attente, en agent : les services ne démarrent plus seuls. systemctl reste installé et utilisable à la main en root."),
    h("p", { class: "hint" }, "Distributions : Debian, Ubuntu, Fedora/RHEL et dérivées, openSUSE, Arch. Pas Alpine (OpenRC, paquets sans unit files)."),
    h("h3", {}, `État de « ${i.name} »`),
    kv([
      ["systemctl", i.services ? h("span", { class: "badge ok" }, "actif") : h("span", { class: "badge" }, "coupé")],
      ["Processus principal", h("code", {}, i.services ? "lbp-boot (root)" : "sleep infinity (agent)")],
      ["systemctl de remplacement", i.systemctl ? h("code", {}, i.systemctl) : h("span", { class: "muted" }, "absent : installé à l'activation")],
    ]),
  ], (d) => [h("button", { onclick: () => d.close() }, "Fermer")]);
}

// Active ou coupe systemctl (administrateurs) après confirmation ; renvoie l'instance mise à jour (null si
// annulé). À l'activation, montre d'abord ce qui sera fait dans le conteneur (plan détecté par le serveur).
async function setServices(i) {
  const enable = !i.services;
  if (!enable) {
    const text = "Le conteneur va être recréé en simple attente, en agent : les services activés ne démarreront plus avec lui "
      + "(systemctl reste installé et utilisable à la main en root). Snapshot automatique avant : /work, paquets installés et /home/agent "
      + "sont conservés ; les processus et les consoles ouvertes sont coupés.";
    if (!(await confirmBox(`Couper systemctl sur « ${i.name} » ?`, text, "Couper"))) return null;
    return api("POST", `/api/instances/${i.name}/services`, { enabled: false });
  }
  const p = await api("GET", `/api/instances/${i.name}/services/plan`);
  const distro = p.pretty || p.distro || "distribution inconnue";
  if (!p.supported) {
    await new Promise((resolve) => modal(`systemctl impossible sur « ${i.name} »`,
      [h("p", { class: "warn-box" }, `${distro} : ${p.reason}`)], (d) => [h("button", { onclick: () => d.close() }, "Fermer")])
      .addEventListener("close", resolve));
    return null;
  }
  const steps = [];
  if (!p.installed && !p.rootCaps) steps.push(h("li", {}, "Recréation du conteneur avec les capacités root (snapshot automatique avant), systemctl encore coupé."));
  if (!p.installed) {
    steps.push(h("li", {}, "Commandes lancées en root dans le conteneur, dans l'ordre :", h("pre", { class: "plan-cmds" }, p.commands.join("\n"))));
    if (p.files.length) steps.push(h("li", {}, "Fichiers déposés par laBoxPilot (755, root) :",
      h("ul", {}, p.files.map((f) => h("li", {}, h("code", {}, f.path), " ← " + f.source + " ", h("span", { class: "muted" }, "sha256 " + f.sha256.slice(0, 12) + "…"))))));
  }
  steps.push(h("li", {}, "Recréation avec lbp-boot en root comme processus principal (snapshot automatique avant) : au démarrage, "
    + "« systemctl default » lance les services déjà activés (systemctl enable). /work, paquets et /home/agent sont conservés ; processus et consoles coupés."));
  const body = h("div", {},
    h("p", { class: p.installed ? "hint" : "warn-box" }, p.installed
      ? `${distro} : systemctl de remplacement et lbp-boot déjà présents, rien n'est installé.`
      : `${distro} : systemctl de remplacement absent, laBoxPilot va l'installer` + (p.commands.some((c) => /install/.test(c)) ? " (paquets : accès Internet de l'instance requis)." : ".")),
    h("ol", { class: "plan-steps" }, steps),
    p.rootCaps ? null : h("p", { class: "hint" }, "Les commandes root restent refusées tant que l'interrupteur Root n'est pas autorisé."),
    h("details", { class: "plan-df" }, h("summary", {}, "Équivalent Dockerfile"),
      h("pre", {}, p.dockerfile), h("button", { class: "small", onclick: () => copy(p.dockerfile) }, "Copier")));
  if (!(await confirmBox(`Activer systemctl sur « ${i.name} » ?`, "", p.installed ? "Activer" : "Installer et activer", { node: body }))) return null;
  if (!p.installed) toast(`${i.name} : installation de systemctl en cours…`);
  return api("POST", `/api/instances/${i.name}/services`, { enabled: true });
}

// Autorise ou interdit le routage IP (administrateurs) après confirmation ; renvoie l'instance mise
// à jour (null si annulé). Recréation du conteneur dans les deux sens.
async function setForward(i) {
  const enable = !i.forward;
  const text = (enable
    ? "Le conteneur va être recréé avec net.ipv4.ip_forward=1 et les capacités NET_ADMIN et NET_RAW (routes, iptables/nftables, utilisables en root). "
    : "Le conteneur va être recréé sans routage IP ni NET_ADMIN / NET_RAW. ")
    + "Snapshot automatique avant : /work, paquets installés et /home/agent sont conservés ; les processus et les consoles ouvertes sont coupés.";
  if (!(await confirmBox(enable ? `Autoriser le routage IP sur « ${i.name} » ?` : `Interdire le routage IP sur « ${i.name} » ?`, text, enable ? "Autoriser" : "Interdire"))) return null;
  return api("POST", `/api/instances/${i.name}/forward`, { enabled: enable });
}

// Bloc « systemctl » de l'onglet Accès root : état, systemctl du conteneur, bascule, explication.
function servicesSection(ctx) {
  const i = ctx.inst;
  const btn = h("button", { class: i.services ? "danger" : "primary", onclick: async () => {
    btn.disabled = true;
    try {
      const v = await setServices(i);
      if (v) ctx.updated(v, v.services ? "systemctl activé." : "systemctl coupé.");
    } catch (e) { ctx.error(e.message); }
    btn.disabled = false;
  } }, i.services ? "Couper systemctl" : "Activer systemctl");
  return h("div", { class: "cfg-section" },
    h("h3", {}, "systemctl (services au démarrage) ",
      h("button", { class: "info-btn", title: "À quoi ça sert", "aria-label": "À quoi ça sert", onclick: () => servicesInfo(i) }, icon("info", 15))),
    kv([
      ["État", i.services ? h("span", { class: "badge ok" }, "actif") : h("span", { class: "badge" }, "coupé")],
      ["Processus principal", i.services ? h("code", {}, "lbp-boot (root)") : h("code", {}, "sleep infinity (agent)")],
      ["systemctl de remplacement", i.systemctl ? h("code", {}, i.systemctl) : h("span", { class: "muted" }, "absent : installé à l'activation")],
    ]),
    h("p", { class: "hint" }, "Les services activés par « systemctl enable » (apt les active à l'installation) démarrent avec le conteneur et s'arrêtent proprement avec lui. "
      + "S'il manque, le systemctl de remplacement est installé à l'activation selon la distribution ; les commandes sont affichées avant confirmation."),
    h("div", { class: "cfg-actions" }, btn));
}

// Description de l'instance, modifiable dans l'onglet Général (stockée par laBoxPilot, sans
// recréation du conteneur). Entrée : enregistrer ; Échap : annuler.
function descEditor(ctx) {
  const i = ctx.inst, box = h("div", { class: "desc-edit" });
  const show = () => box.replaceChildren(
    i.description ? h("span", {}, i.description) : h("span", { class: "muted" }, "aucune"),
    h("button", { class: "small", title: "Modifier la description", onclick: edit }, "Modifier"));
  function edit() {
    const input = h("input", { type: "text", value: i.description || "", maxlength: "500", placeholder: "Description de l'instance", "aria-label": "Description" });
    const save = h("button", { class: "small primary", onclick: async () => {
      save.disabled = true;
      try {
        const v = await api("PUT", `/api/instances/${i.name}/description`, { description: input.value });
        ctx.updated(v, "Description enregistrée.");
      } catch (e) { ctx.error(e.message); save.disabled = false; }
    } }, "Enregistrer");
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") { e.preventDefault(); save.click(); }
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); show(); }
    });
    box.replaceChildren(input, save, h("button", { class: "small", onclick: show }, "Annuler"));
    input.focus();
  }
  show();
  return box;
}

// Active ou retire l'accès root (administrateurs) après confirmation ; renvoie l'instance
// mise à jour (null si annulé). L'activation recrée le conteneur s'il a été créé sans les
// capacités nécessaires.
async function setRoot(i) {
  const enable = !i.root;
  const text = enable
    ? (i.rootCaps
      ? "Les commandes en root (console root, exec avec as_root) seront de nouveau autorisées."
      : "Le conteneur va être recréé avec les capacités nécessaires à apt, à partir d'un snapshot automatique : /work, paquets installés et /home/agent sont conservés ; les processus et les consoles ouvertes sont coupés.")
    : "Les commandes en root seront refusées. Le conteneur n'est pas recréé : les paquets déjà installés restent.";
  if (!(await confirmBox(enable ? `Autoriser root sur « ${i.name} » ?` : `Retirer root sur « ${i.name} » ?`, text, enable ? "Autoriser" : "Retirer"))) return null;
  return api("POST", `/api/instances/${i.name}/root`, { enabled: enable });
}

// --- Ports publiés sur l'hôte (administrateurs) ---------------------------------------------

const PORT_DEFAULT_IP = "127.0.0.1";
function isWildcard(ip) { return ip === "0.0.0.0" || ip === "::"; }
function hostAddr(p) { return (p.ip.includes(":") ? `[${p.ip}]` : p.ip) + ":" + p.host; }

// Adresses d'exposition : 127.0.0.1, 0.0.0.0, adresses de l'hôte nommées par un administrateur
// (Paramètres › Adresses) puis adresses détectées au démarrage (ponts Docker exclus).
// Liste chargée une fois, rechargée après modification.
let hostAddrList = null, hostAddrScan = { detected: [] }, hostAddrReq = null;
function loadHostAddrs(force = false) {
  if (force || !hostAddrReq) {
    hostAddrReq = api("GET", "/api/host-addresses")
      .then((r) => { hostAddrScan = r.scan || { detected: [] }; return (hostAddrList = r.addresses || []); })
      .catch(() => (hostAddrList = hostAddrList || []));
  }
  return hostAddrReq;
}
function ipOptions(sel, cur) {
  const named = hostAddrList || [];
  const opts = [["127.0.0.1", "127.0.0.1 · hôte seulement"], ["0.0.0.0", "0.0.0.0 · toutes les interfaces"],
    ...named.map((a) => [a.ip, `${a.name} · ${a.ip}`]),
    ...(hostAddrScan.detected || []).filter((d) => !named.some((a) => a.ip === d.ip))
      .map((d) => [d.ip, `${d.iface || "?"} · ${d.ip} (détectée)`])];
  if (cur && !opts.some(([v]) => v === cur)) opts.push([cur, `${cur} · non référencée`]);
  sel.replaceChildren(...opts.map(([v, t]) => h("option", { value: v }, t)));
  sel.value = cur;
}
// Sélecteur d'adresse d'écoute, complété quand la liste nommée arrive.
function ipSelect(cur, onchange) {
  const sel = h("select", { class: "ip-sel", "aria-label": "Adresse d'écoute sur l'hôte" });
  ipOptions(sel, cur);
  if (!hostAddrList) loadHostAddrs().then(() => ipOptions(sel, sel.value));
  if (onchange) sel.addEventListener("change", onchange);
  return sel;
}

// Onglet Ports : édite la liste des ports publiés ; l'enregistrement recrée le conteneur.
function portsEditor(ctx) {
  const i = ctx.inst;
  const rows = h("tbody", {});
  const addRow = (p = {}) => {
    const ip = ipSelect(p.ip || PORT_DEFAULT_IP, () => paintWarn());
    const host = h("input", { type: "number", min: "1", max: "65535", value: p.host || "", placeholder: "8080", "aria-label": "Port hôte" });
    const cont = h("input", { type: "number", min: "1", max: "65535", value: p.container || "", placeholder: "80", "aria-label": "Port conteneur" });
    const proto = h("select", { "aria-label": "Protocole" }, ["tcp", "udp"].map((v) => h("option", { value: v, selected: (p.proto || "tcp") === v }, v)));
    const warn = h("td", { class: "port-warn" });
    const paintWarn = () => { warn.textContent = isWildcard(ip.value) ? "toutes interfaces" : ""; };
    paintWarn();
    const tr = h("tr", {}, h("td", {}, ip), h("td", {}, host), h("td", { class: "arrow" }, "→"), h("td", {}, cont), h("td", {}, proto), warn,
      h("td", {}, h("button", { class: "small", "aria-label": "Retirer ce port", onclick: () => tr.remove() }, "✕")));
    tr._read = () => ({ ip: ip.value, host: +host.value, container: +cont.value, proto: proto.value });
    rows.append(tr);
    if (!p.host) host.focus();
  };
  (i.ports || []).forEach(addRow);
  const save = h("button", { class: "primary", onclick: async () => {
    ctx.clear();
    const ports = [...rows.children].map((tr) => tr._read());
    if (ports.some((p) => !p.host || !p.container)) { ctx.error("Port hôte et port conteneur obligatoires."); return; }
    save.disabled = true; save.textContent = "Recréation…";
    try {
      ctx.updated(await api("PUT", `/api/instances/${i.name}/ports`, { ports }), "Ports appliqués, conteneur recréé.");
    } catch (e) { ctx.error(e.message); save.disabled = false; save.textContent = "Appliquer"; }
  } }, "Appliquer");
  return h("div", {},
    h("p", {}, "Ports du conteneur publiés sur l'hôte Docker (équivalent de docker run -p IP:HÔTE:CONTENEUR/proto)."),
    h("table", { class: "ports-edit" },
      h("thead", {}, h("tr", {}, h("th", {}, "Adresse hôte"), h("th", {}, "Port hôte"), h("th", {}), h("th", {}, "Port conteneur"), h("th", {}, "Proto"), h("th", {}), h("th", {}))),
      rows),
    h("button", { class: "small", onclick: () => addRow() }, "+ Ajouter un port"),
    h("div", { class: "hint" }, `Adresse par défaut ${PORT_DEFAULT_IP} : le port n'est joignable que depuis l'hôte (tunnel SSH, reverse proxy local). `
      + "0.0.0.0 l'ouvre sur toutes les interfaces de l'hôte, sans passer par le reverse proxy ni l'authentification de laBoxPilot. "
      + "Une adresse nommée (Paramètres › Adresses) ne l'ouvre que sur cette interface de l'hôte."),
    h("p", { class: "warn-box" }, "Appliquer recrée le conteneur à partir d'un snapshot automatique : /work, paquets installés et /home/agent sont conservés ; "
      + "les processus et les consoles ouvertes sont coupés. Une instance arrêtée reste arrêtée."),
    h("div", { class: "cfg-actions" }, save));
}

// --- Volumes supplémentaires -------------------------------------------------------------------
/* En plus de /work : volumes Docker nommés (créés par Docker s'ils n'existent pas) ou, pour les
   administrateurs, dossiers de l'hôte en chemin complet sous BIND_ROOTS (défaut WORK_ROOT).
   Un utilisateur ne monte que des volumes laboxpilot-<instance>-..., purgés avec l'instance.
   Docker ne modifie pas les montages d'un conteneur : l'enregistrement le recrée (snapshot
   automatique avant). */

function mountsEditor(ctx) {
  const i = ctx.inst, prefix = `laboxpilot-${i.name}-`;
  const rows = h("tbody", {});
  const vols = h("datalist", { id: "mount-vols" });
  const roots = h("span", {});
  const addRow = (m = {}) => {
    const locked = !me.admin && m.type === "bind"; // monté par un administrateur : gardé ou retiré, pas modifié
    const type = h("select", { "aria-label": "Type", disabled: locked },
      h("option", { value: "volume", selected: m.type !== "bind" }, "volume Docker"),
      h("option", { value: "bind", selected: m.type === "bind", disabled: !me.admin && m.type !== "bind" }, "dossier de l'hôte"));
    const src = h("input", { value: m.source || "", disabled: locked, "aria-label": "Source", class: "mono" });
    const dst = h("input", { value: m.target || "", disabled: locked, placeholder: "/srv/data", "aria-label": "Point de montage dans le conteneur", class: "mono" });
    const ro = h("input", { type: "checkbox", checked: !!m.readOnly, disabled: locked, "aria-label": "Lecture seule" });
    const paintType = () => {
      const bind = type.value === "bind";
      src.placeholder = bind ? "/chemin/complet/sur/l'hôte" : me.admin ? "nom du volume" : prefix + "data";
      if (bind) src.removeAttribute("list"); else src.setAttribute("list", "mount-vols");
    };
    type.addEventListener("change", paintType);
    paintType();
    if (!m.source && !me.admin) src.value = prefix;
    const tr = h("tr", {}, h("td", {}, type), h("td", {}, src), h("td", { class: "arrow" }, "→"), h("td", {}, dst),
      h("td", {}, h("label", { class: "ro", title: "Lecture seule" }, ro, "lecture seule")),
      h("td", {}, h("button", { class: "small", "aria-label": "Retirer ce volume", onclick: () => tr.remove() }, "✕")));
    tr._read = () => ({ type: type.value, source: src.value.trim(), target: dst.value.trim(), readOnly: ro.checked });
    rows.append(tr);
    if (!m.source) (me.admin ? src : dst).focus();
  };
  (i.mounts || []).forEach(addRow);
  if (me.admin) {
    api("GET", "/api/volumes").then((v) => {
      vols.replaceChildren(...(v.volumes || []).map((n) => h("option", { value: n })));
      roots.replaceChildren(...((v.bindRoots || []).length
        ? ["Dossiers de l'hôte autorisés sous : ", ...v.bindRoots.flatMap((r, k) => (k ? [", ", h("code", {}, r)] : [h("code", {}, r)])), " (BIND_ROOTS). "]
        : ["Aucun dossier de l'hôte montable (BIND_ROOTS et WORK_ROOT non définis). "]));
    }).catch(() => {});
  }
  const save = h("button", { class: "primary", onclick: async () => {
    ctx.clear();
    const mounts = [...rows.children].map((tr) => tr._read());
    if (mounts.some((m) => !m.source || !m.target)) { ctx.error("Source et point de montage obligatoires."); return; }
    save.disabled = true; save.textContent = "Recréation…";
    try {
      ctx.updated(await api("PUT", `/api/instances/${i.name}/mounts`, { mounts }), "Volumes appliqués, conteneur recréé.");
    } catch (e) { ctx.error(e.message); save.disabled = false; save.textContent = "Appliquer"; }
  } }, "Appliquer");
  return h("div", {},
    h("p", {}, "Volumes montés en plus de /work (équivalent de docker run -v SOURCE:CIBLE[:ro]), pour les commandes et les services de l'instance ; "
      + "les outils de fichiers MCP restent limités à /work."),
    vols,
    h("table", { class: "ports-edit mounts-edit" },
      h("thead", {}, h("tr", {}, h("th", {}, "Type"), h("th", {}, "Source"), h("th", {}), h("th", {}, "Point de montage"), h("th", {}), h("th", {}))),
      rows),
    h("button", { class: "small", onclick: () => addRow() }, "+ Ajouter un volume"),
    h("div", { class: "hint" }, me.admin
      ? [roots, "Chemin complet sur l'hôte Docker ; le dossier doit exister (sinon Docker le crée, propriétaire root) et appartenir à l'uid 1000 pour être modifiable par l'agent. "
        + "Un volume Docker absent est créé. La purge de l'instance n'efface que les volumes " + prefix + "…, jamais un dossier de l'hôte."]
      : `Volumes Docker nommés ${prefix}… (créés s'ils n'existent pas, effacés par la purge de l'instance). Le montage d'un dossier de l'hôte est réservé aux administrateurs.`),
    h("p", { class: "warn-box" }, "Appliquer recrée le conteneur à partir d'un snapshot automatique : /work, paquets installés et /home/agent sont conservés ; "
      + "les processus et les consoles ouvertes sont coupés. Une instance arrêtée reste arrêtée."),
    h("div", { class: "cfg-actions" }, save));
}

// --- Réseaux supplémentaires -------------------------------------------------------------------
/* Chaque instance a son réseau bridge isolé (laboxpilot-<nom>). L'onglet Réseaux la relie en plus
   à d'autres réseaux gérés par laBoxPilot (réseau isolé d'une autre instance, ou autre réseau
   portant le label laboxpilot.managed) : docker network connect / disconnect, à chaud, sans
   recréation. Un utilisateur ne voit que les réseaux de ses instances. */

function networksEditor(ctx) {
  const i = ctx.inst, own = `laboxpilot-${i.name}`;
  const list = h("div", { class: "net-list" }, h("p", { class: "muted" }, "Chargement des réseaux…"));
  const checks = [];
  const save = h("button", { class: "primary", disabled: true, onclick: async () => {
    ctx.clear();
    save.disabled = true; save.textContent = "Application…";
    try {
      const networks = checks.filter((c) => c.checked).map((c) => c.value);
      ctx.updated(await api("PUT", `/api/instances/${i.name}/networks`, { networks }), "Réseaux appliqués.");
    } catch (e) { ctx.error(e.message); save.disabled = false; save.textContent = "Appliquer"; }
  } }, "Appliquer");
  const current = new Set(i.networks || []);
  const dirty = () => { save.disabled = !checks.some((c) => c.checked !== current.has(c.value)); };
  api("GET", "/api/networks").then((nets) => {
    // Réseaux partagés utilisables, plus les rattachements actuels (réseau propre d'une autre
    // instance : rattachement hérité, gardé tant qu'on ne le décoche pas).
    const others = nets.filter((n) => n.name !== own && (n.usable || current.has(n.name)));
    for (const n of current) if (!others.some((o) => o.name === n)) others.push({ name: n, attached: [i.name], gone: true });
    if (!others.length) {
      list.replaceChildren(h("p", { class: "muted" }, "Aucun réseau partagé disponible : créez-en un dans la vue Topologie (panneau Réseaux)."));
      return;
    }
    list.replaceChildren(...others.map((n) => {
      const cb = h("input", { type: "checkbox", value: n.name, checked: current.has(n.name), onchange: dirty });
      checks.push(cb);
      const peers = (n.attached || []).filter((a) => a !== i.name);
      const legacy = !n.gone && !!n.instance;
      return h("label", { class: "net-row" + (legacy ? " legacy" : "") }, cb,
        h("span", { class: "net-main" }, h("code", {}, n.name),
          h("span", { class: "hint" }, n.gone ? "réseau introuvable ou d'un autre compte (retirer la coche pour le détacher)"
            : (n.instance ? `réseau propre de l'instance ${n.instance}` : "réseau partagé" + (n.subnet ? ` ${n.subnet}` : "")) + (n.internet ? " · accès Internet" : n.instance ? " · sans accès Internet" : " · interne"),
            peers.length ? ` · aussi relié : ${peers.join(", ")}` : ""),
          legacy ? h("span", { class: "hint warn-text" }, "⚠ Rattachement hérité : un réseau propre est réservé à son instance. "
            + "Pour relier ces instances, passer par un réseau partagé, puis décocher celui-ci.") : null));
    }));
  }).catch((e) => list.replaceChildren(h("p", { class: "err" }, e.message)));
  return h("div", {},
    cfgSection("Réseau propre",
      h("div", { class: "net-row fixed" }, h("input", { type: "checkbox", checked: true, disabled: true, "aria-label": "Réseau propre (toujours relié)" }),
        h("span", { class: "net-main" }, h("code", {}, own), h("span", { class: "hint" }, "bridge dédié, réservé à cette instance, toujours relié ; accès Internet "
          + (i.internet && i.internet[own] === true ? "autorisé (NAT)" : i.internet && i.internet[own] === false ? "interdit (internal)" : "inconnu")
          + " : interrupteur sur la carte de l'instance ou dans la vue Topologie")))),
    cfgSection("Réseaux partagés", list,
      h("p", { class: "hint" }, "Les réseaux partagés se créent dans la vue Topologie (panneau Réseaux) ; toujours internes, ils ne servent qu'aux échanges entre instances. "
        + `Les instances d'un même réseau se joignent par le nom de leur conteneur (laboxpilot-<nom>, ici ${own}). `
        + "Appliqué à chaud, sans recréer le conteneur : les consoles et /work ne sont pas touchés."),
      h("p", { class: "warn-box" }, "Relier deux instances lève l'isolement réseau entre elles : tous leurs ports sont joignables l'une depuis l'autre."),
      h("div", { class: "cfg-actions" }, save)));
}

// --- Snapshots d'instance ------------------------------------------------------------------------
/* docker commit de la couche inscriptible (paquets, /etc, /home/agent) en image
   laboxpilot-snap/<instance>:<date>. /work (volume) et les processus ne sont pas compris.
   Un snapshot automatique précède chaque recréation (ports, root, restauration). */

function snapKind(s) {
  return s.kind === "auto" ? h("span", { class: "badge", title: "Pris automatiquement avant une recréation du conteneur" }, "auto")
    : h("span", { class: "badge acc" }, "manuel");
}

function snapshotsEditor(ctx) {
  const i = ctx.inst;
  const rows = h("tbody", {}, h("tr", {}, h("td", { colspan: "5", class: "muted" }, "Chargement des snapshots…")));
  const count = h("span", { class: "muted" });
  const note = h("input", { placeholder: "Note facultative (ex. avant mise à jour)", maxlength: "200", "aria-label": "Note du snapshot" });
  const take = h("button", { class: "primary", onclick: async () => {
    ctx.clear();
    take.disabled = true; take.textContent = "Snapshot…";
    try {
      const sn = await api("POST", `/api/instances/${i.name}/snapshots`, { note: note.value });
      note.value = "";
      ctx.notice(`Snapshot ${sn.tag} pris.`);
      await load();
    } catch (e) { ctx.error(e.message); }
    take.disabled = false; take.textContent = "Prendre un snapshot";
  } }, "Prendre un snapshot");

  async function restore(sn) {
    const ok = await confirmBox(`Restaurer « ${sn.tag} » ?`,
      `Le conteneur de ${i.name} va être recréé depuis ce snapshot, avec la configuration actuelle (ressources, ports, réseaux, /work). `
      + "L'état courant est d'abord figé dans un snapshot automatique. /work n'est pas touché ; les processus et les consoles ouvertes sont coupés.", "Restaurer");
    if (!ok) return;
    ctx.clear();
    ctx.notice("Restauration en cours…");
    try {
      ctx.updated(await api("POST", `/api/instances/${i.name}/restore`, { ref: sn.ref }), `Snapshot ${sn.tag} restauré.`);
    } catch (e) { ctx.error(e.message); }
  }
  async function remove(sn) {
    if (!(await confirmBox(`Supprimer « ${sn.tag} » ?`, "L'image du snapshot est supprimée de l'hôte Docker. Irréversible.", "Supprimer"))) return;
    ctx.clear();
    try {
      await api("DELETE", `/api/snapshots?ref=${encodeURIComponent(sn.ref)}`);
      ctx.notice(`Snapshot ${sn.tag} supprimé.`);
      await load();
    } catch (e) { ctx.error(e.message); }
  }

  async function load() {
    let r;
    try { r = await api("GET", `/api/instances/${i.name}/snapshots`); } catch (e) {
      rows.replaceChildren(h("tr", {}, h("td", { colspan: "5", class: "err" }, e.message)));
      return;
    }
    const list = r.snapshots || [];
    count.textContent = `${list.length} / ${r.max} gardés`;
    if (!list.length) {
      rows.replaceChildren(h("tr", {}, h("td", { colspan: "5", class: "muted" }, "Aucun snapshot.")));
      return;
    }
    rows.replaceChildren(...list.map((sn) => {
      const current = (sn.usedBy || []).includes(i.name);
      const others = (sn.usedBy || []).filter((n) => n !== i.name);
      return h("tr", { class: current ? "current" : "" },
        h("td", {}, h("div", {}, fmtDate(sn.created)), h("code", { class: "muted small-code" }, sn.tag)),
        h("td", {}, snapKind(sn), current ? [" ", h("span", { class: "badge ok", title: "Le conteneur actuel tourne sur ce snapshot" }, "en cours")] : null),
        h("td", { class: "snap-note" }, sn.note || h("span", { class: "muted" }, "—"),
          others.length ? h("div", { class: "hint" }, `base de : ${others.join(", ")}`) : null),
        h("td", { class: "num" }, sn.size >= 0 ? fmtSize(sn.size) : "?"),
        h("td", { class: "snap-actions" },
          h("button", { class: "small", disabled: current, title: current ? "Déjà en cours" : "Recréer le conteneur depuis ce snapshot", onclick: () => restore(sn) }, "Restaurer"),
          h("button", { class: "small", title: "Créer une nouvelle instance à partir de ce snapshot", onclick: () => createInstanceDialog(() => { ctx.refresh(); ctx.notice("Instance créée à partir du snapshot."); load(); }, { snapshot: sn, from: i }) }, "Cloner"),
          h("button", { class: "small icon-only", disabled: (sn.usedBy || []).length > 0, "aria-label": "Supprimer ce snapshot",
            title: (sn.usedBy || []).length ? `Utilisé par ${sn.usedBy.join(", ")}` : "Supprimer", onclick: () => remove(sn) }, icon("trash", 14))));
    }));
  }
  load();

  return h("div", {},
    cfgSection("Nouveau snapshot",
      h("div", { class: "snap-take" }, note, take),
      h("p", { class: "hint" }, "Fige le système de fichiers du conteneur (paquets installés, /etc, /home/agent) dans une image locale. "
        + "Non compris : /work (volume déjà persistant) et l'état d'exécution (processus, mémoire). Le conteneur est mis en pause quelques secondes.")),
    cfgSection("Snapshots", h("div", { class: "snap-count" }, count),
      h("table", { class: "snaps" },
        h("thead", {}, h("tr", {}, h("th", {}, "Date"), h("th", {}, "Type"), h("th", {}, "Note"), h("th", { class: "num" }, "Couche"), h("th", {}))),
        rows),
      h("p", { class: "hint" }, "Un snapshot automatique est pris avant chaque recréation du conteneur (ports, accès root, restauration) : les paquets installés ne sont plus perdus. "
        + "Au-delà du maximum, les snapshots automatiques les plus anciens sont supprimés ; les manuels jamais. "
        + "Les snapshots restent après la suppression de l'instance (sauf purge) et permettent de la recréer depuis « Nouvelle instance »."),
      h("p", { class: "hint" }, "Couche : place ajoutée par le snapshot sur l'hôte Docker (les couches précédentes sont partagées).")));
}

// --- Time navigator ------------------------------------------------------------------------------
/* Frise des snapshots d'une instance. Chaque snapshot enregistre aussi la configuration de
   l'instance (ressources, ports, volumes, root, routage IP, réseaux, accès Internet) : en
   choisissant un point, on voit élément par élément ce qui serait remis à l'état du snapshot,
   puis on restaure en un clic (snapshot automatique de l'état courant avant). Les snapshots pris
   avant l'enregistrement de la configuration se restaurent en fichiers seulement. */

const TN_KEY = "laboxpilot-timeline-instance";

async function viewTimeline(main) {
  // Seules les instances qui ont au moins un snapshot ont une frise.
  const [all, sl] = await Promise.all([api("GET", "/api/instances"), api("GET", "/api/snapshots")]);
  const withSnap = new Set(((sl && sl.snapshots) || []).map((sn) => sn.instance));
  const items = all.filter((i) => withSnap.has(i.name));
  const head = h("div", { class: "head" }, h("h1", {}, "Time navigator"));
  main.append(head);
  if (!items.length) {
    main.append(h("div", { class: "card empty" }, all.length ? "Aucune instance n'a de snapshot : prenez-en un depuis Configuration › Snapshots d'une instance."
      : "Aucune instance."));
    return;
  }
  const want = new URLSearchParams(location.search).get("i") || (() => { try { return localStorage.getItem(TN_KEY); } catch { return null; } })();
  let inst = items.find((i) => i.name === want) || items[0];
  const pick = h("select", { class: "tn-pick", "aria-label": "Instance", onchange: () => {
    inst = items.find((i) => i.name === pick.value);
    try { localStorage.setItem(TN_KEY, inst.name); } catch { /* stockage indisponible */ }
    history.replaceState({}, "", `/timeline?i=${encodeURIComponent(inst.name)}`);
    load(null);
  } }, items.map((i) => h("option", { value: i.name, selected: i.name === inst.name }, i.name)));
  head.append(pick, h("span", { class: "muted hint" }, `${items.length} instance${items.length > 1 ? "s" : ""} avec snapshots`));
  const frise = h("div", { class: "tn-frise" });
  const detail = h("div", { class: "tn-detail" });
  main.append(h("p", { class: "muted hint" }, "Chaque point est un snapshot de l'instance. Choisissez-en un pour voir ce qui serait restauré "
      + "(système de fichiers et configuration enregistrée), puis restaurez-le en un clic. L'état courant est toujours figé avant."),
    h("div", { class: "card tn-card" }, frise, h("div", { class: "tn-legend muted" },
      h("span", {}, h("i", { class: "tn-dot manual" }), "manuel"),
      h("span", {}, h("i", { class: "tn-dot auto" }), "automatique (avant une recréation)"),
      h("span", {}, h("i", { class: "tn-dot legacy" }), "fichiers seulement (sans configuration)"),
      h("span", {}, h("i", { class: "tn-dot now" }), "état actuel"))),
    detail);

  async function load(select) {
    frise.replaceChildren(h("div", { class: "muted" }, "Chargement…"));
    detail.replaceChildren();
    let r;
    try { r = await api("GET", `/api/instances/${inst.name}/snapshots`); } catch (e) {
      frise.replaceChildren(h("div", { class: "err" }, e.message));
      return;
    }
    const list = (r.snapshots || []).slice().sort((a, b) => new Date(a.created) - new Date(b.created));
    if (!list.length) {
      frise.replaceChildren(h("div", { class: "muted" }, `Aucun snapshot pour ${inst.name} : prenez-en un depuis Configuration › Snapshots. `
        + "Un snapshot automatique est aussi pris avant chaque recréation du conteneur."));
      return;
    }
    const pts = list.map((sn) => {
      const current = (sn.usedBy || []).includes(inst.name);
      const btn = h("button", { class: "tn-pt", type: "button", title: `${sn.tag}${sn.note ? " · " + sn.note : ""}`, onclick: () => choose(sn, btn) },
        h("span", { class: "tn-kind" }, sn.kind === "auto" ? "auto" : "manuel"),
        h("i", { class: "tn-dot " + (!sn.config ? "legacy" : sn.kind === "auto" ? "auto" : "manual") + (current ? " cur" : "") }),
        h("span", { class: "tn-date" }, shortDate(sn.created)),
        h("span", { class: "tn-note" }, sn.note || (current ? "en cours" : "")));
      btn.dataset.ref = sn.ref;
      return btn;
    });
    frise.replaceChildren(h("div", { class: "tn-track" }, h("div", { class: "tn-line" }), pts,
      h("div", { class: "tn-pt now", title: "Configuration et système de fichiers actuels" },
        h("span", { class: "tn-kind" }, inst.status === "running" ? "démarrée" : inst.status),
        h("i", { class: "tn-dot now" }), h("span", { class: "tn-date" }, "Maintenant"), h("span", { class: "tn-note" }, ""))));
    const sel = pts.find((b) => b.dataset.ref === select) || pts[pts.length - 1];
    sel.click();
    sel.scrollIntoView({ block: "nearest", inline: "center" });
  }

  async function choose(sn, btn) {
    frise.querySelectorAll(".tn-pt.sel").forEach((b) => b.classList.remove("sel"));
    btn.classList.add("sel");
    detail.replaceChildren(h("div", { class: "card muted" }, "Comparaison avec l'état actuel…"));
    let p;
    try { p = await api("GET", `/api/instances/${inst.name}/restore-plan?ref=${encodeURIComponent(sn.ref)}`); } catch (e) {
      detail.replaceChildren(h("div", { class: "banner bad" }, e.message));
      return;
    }
    if (!btn.classList.contains("sel")) return; // autre point choisi entre-temps
    detail.replaceChildren(restorePanel(inst, sn, p, async (res) => {
      const items2 = await api("GET", "/api/instances");
      inst = items2.find((i) => i.name === inst.name) || inst;
      await load(sn.ref);
      return res;
    }));
  }
  await load(null);
}

function restoreStatus(it) {
  if (it.blocking && it.changed) return h("span", { class: "badge bad" }, "bloquant");
  if (it.missing) return h("span", { class: "badge warn" }, "supprimé");
  if (it.ignored) return h("span", { class: "badge" }, "ignoré");
  if (!it.changed) return h("span", { class: "muted tn-same" }, "identique");
  if (it.admin && !me.admin) return h("span", { class: "badge warn", title: "Changement réservé aux administrateurs" }, "admin");
  return h("span", { class: "badge acc" }, "restauré");
}

function restorePanel(inst, sn, p, done) {
  const msg = h("div", {});
  const changed = p.items.filter((it) => it.changed && !it.ignored);
  const blocking = p.items.filter((it) => it.changed && it.blocking);
  const needAdmin = !me.admin && p.items.some((it) => it.changed && it.admin);
  const missing = p.items.filter((it) => it.missing);
  const recreate = missing.length ? h("input", { type: "checkbox", checked: true }) : null;
  const start = h("input", { type: "checkbox", checked: inst.status === "running" });
  // Ressources différentes : reprises du snapshot par défaut, ou gardées (case décochée).
  const resIt = p.items.find((it) => it.key === "resources" && it.changed);
  const takeRes = resIt ? h("input", { type: "checkbox", checked: !resIt.warning }) : null;
  const onlyDiff = h("input", { type: "checkbox", checked: false, onchange: () => rows.classList.toggle("only-diff", onlyDiff.checked) });
  const rows = h("tbody", {}, p.items.map((it) => h("tr", { class: (it.changed && !it.ignored ? "chg" : "same") + (it.blocking && it.changed ? " block" : "") },
    h("td", { class: "tn-el" }, it.label),
    h("td", { class: "tn-val" }, it.snapshot),
    h("td", { class: "tn-val" }, it.current),
    h("td", { class: "tn-st" }, restoreStatus(it), it.warning ? h("div", { class: "hint" }, it.warning) : null))));
  const none = changed.length === 0;
  const go = h("button", { class: "primary", disabled: none || blocking.length > 0 || needAdmin,
    title: none ? "L'instance est déjà dans cet état" : null, onclick: async () => {
    const n = changed.length;
    const ok = await confirmBox(`Restaurer ${inst.name} au ${fmtDate(sn.created)} ?`,
      (p.full ? `${n} élément${n > 1 ? "s" : ""} remis à l'état du snapshot ${sn.tag}. ` : `Système de fichiers du snapshot ${sn.tag} seulement (configuration actuelle gardée). `)
      + "L'état courant est d'abord figé dans un snapshot automatique. /work n'est pas touché ; processus et consoles ouvertes sont coupés.", "Restaurer");
    if (!ok) return;
    go.disabled = true; go.textContent = "Restauration…";
    msg.replaceChildren(h("div", { class: "banner" }, "Restauration en cours…"));
    try {
      const r = await api("POST", `/api/instances/${inst.name}/restore`, { ref: sn.ref, full: true,
        recreateNetworks: !!(recreate && recreate.checked), start: start.checked,
        keepResources: !!(takeRes && !takeRes.checked) });
      const rs = r.restore || {};
      toast(`${inst.name} restaurée au ${fmtDate(sn.created)}`
        + ((rs.recreated || []).length ? ` · réseau recréé : ${rs.recreated.join(", ")}` : "")
        + ((rs.skipped || []).length ? ` · ignoré : ${rs.skipped.map((k) => k.replace(/^net:/, "")).join(", ")}` : ""));
      await done(r);
    } catch (e) {
      msg.replaceChildren(h("div", { class: "banner bad" }, e.message));
      go.disabled = false; go.textContent = "Restaurer ce point";
    }
  } }, "Restaurer ce point");
  return h("div", { class: "card" },
    h("div", { class: "tn-dh" },
      h("h2", {}, `Snapshot du ${fmtDate(sn.created)}`),
      snapKind(sn),
      p.full ? h("span", { class: "badge ok", title: "Configuration de l'instance enregistrée avec le snapshot" }, "configuration")
        : h("span", { class: "badge warn", title: "Snapshot pris avant l'enregistrement de la configuration" }, "fichiers seulement"),
      (sn.usedBy || []).includes(inst.name) ? h("span", { class: "badge ok", title: "Le conteneur actuel tourne sur ce snapshot" }, "en cours") : null,
      h("div", { class: "spacer" }), h("code", { class: "muted" }, sn.tag)),
    sn.note ? h("p", { class: "tn-notetext" }, sn.note) : null,
    h("h4", { class: "tn-h4" }, "Ce qui sera restauré",
      h("span", { class: "muted tn-count" }, ` · ${changed.length} changement${changed.length > 1 ? "s" : ""} sur ${p.items.length} élément${p.items.length > 1 ? "s" : ""}`),
      h("label", { class: "inline tn-only" }, onlyDiff, "Changements seulement")),
    h("div", { class: "tablewrap" }, h("table", { class: "tn-table" },
      h("thead", {}, h("tr", {}, h("th", {}, "Élément"), h("th", {}, "Dans le snapshot"), h("th", {}, "Actuellement"), h("th", {}, "Restauration"))),
      rows)),
    h("ul", { class: "tn-notes hint" }, p.notes.map((n) => h("li", {}, n))),
    h("div", { class: "tn-opts" },
      recreate ? h("label", { class: "inline" }, recreate, `Recréer ${missing.length > 1 ? "les réseaux partagés supprimés" : "le réseau partagé supprimé"} (${missing.map((it) => it.key.slice(4)).join(", ")})`) : null,
      takeRes ? h("label", { class: "inline" }, takeRes, `Reprendre les ressources du snapshot (${resIt.snapshot}) ; décoché : garder ${resIt.current}`) : null,
      h("label", { class: "inline" }, start, "Démarrer l'instance après restauration")),
    needAdmin ? h("div", { class: "banner bad" }, "Certains changements (root, routage IP, ports, /work, accès Internet, dossiers de l'hôte) sont réservés aux administrateurs.") : null,
    blocking.length ? h("div", { class: "banner bad" }, "Restauration impossible en l'état : " + blocking.map((it) => `${it.label} (${it.warning})`).join(" ; ")) : null,
    msg,
    h("div", { class: "tn-actions" },
      h("button", { title: "Créer une autre instance à partir de ce snapshot, avec sa configuration ; l'instance actuelle n'est pas touchée",
        onclick: () => restoreNewDialog(inst, sn) }, "Restaurer dans une nouvelle instance"), go));
}

// Ports : deux publications se disputent-elles le même port de l'hôte ?
const portClash = (p, q) => p.host === q.host && p.proto === q.proto && (p.ip === q.ip || isWildcard(p.ip) || isWildcard(q.ip));

/* Restaurer un point de la frise dans une nouvelle instance : système de fichiers du snapshot et
   configuration enregistrée, au choix élément par élément. /work est un nouveau volume. */
async function restoreNewDialog(inst, sn) {
  const c = sn.config;
  const [all, nets] = await Promise.all([api("GET", "/api/instances"), api("GET", "/api/networks").catch(() => [])]);
  const stamp = (sn.tag || "").replace(/^\d{4}(\d{4})-(\d{4}).*$/, "$1-$2");
  const name = h("input", { value: `${inst.name}-${stamp}`.slice(0, 31), required: true, pattern: "[a-z][a-z0-9-]{0,30}" });
  const desc = h("input", { value: `${inst.description || inst.name} · restaurée du snapshot du ${fmtDate(sn.created)}` });
  const err = h("div", { class: "err" });
  const rows = [];
  // Ligne d'un élément repris : case à cocher (ou fixe), libellé, valeur, remarque.
  const line = (label, value, o = {}) => {
    const cb = o.fixed ? h("input", { type: "checkbox", checked: true, disabled: true })
      : h("input", { type: "checkbox", checked: !!o.checked, disabled: !!o.disabled });
    rows.push(h("tr", { class: o.disabled ? "same" : "" }, h("td", {}, cb), h("td", { class: "tn-el" }, label),
      h("td", { class: "tn-val" }, value), h("td", { class: "hint" }, o.note || "")));
    return cb;
  };
  const res = c || inst;
  line("Système de fichiers", `snapshot ${sn.tag}`, { fixed: true, note: "paquets, /etc, /home/agent" });
  // Ressources : valeurs du snapshot proposées, modifiables dans les bornes en vigueur.
  const L = me.limits;
  const rMem = resInput(res.memoryMB, L.minMemoryMB, L.maxMemoryMB, 256, "Mémoire (Mo)");
  const rCpus = resInput(res.cpus, L.minCPUs, L.maxCPUs, 0.5, "vCPU");
  const rPids = resInput(res.pids, L.minPids, L.maxPids, 32, "Processus max");
  const over = res.memoryMB > L.maxMemoryMB || res.cpus > L.maxCPUs;
  line("Ressources", h("span", { class: "tn-res" }, rMem, " Mo · ", rCpus, " vCPU · ", rPids, " processus"), { fixed: true,
    note: [!c ? "snapshot sans configuration : ressources actuelles de " + inst.name : "valeurs du snapshot, modifiables",
      over ? [" ", h("span", { class: "badge bad" }, "au-delà des maximums")] : null] });
  line("Volume /work", `laboxpilot-<nom>-work`, { fixed: true, note: "nouveau volume vide (le /work d'origine reste à " + inst.name + ")" });
  const sel = {};
  if (c) {
    const adminNote = me.admin ? "" : "réservé aux administrateurs";
    if (c.root) sel.root = line("Accès root", "activé", { checked: me.admin, disabled: !me.admin, note: adminNote });
    if (c.forward) sel.forward = line("Routage IP", "activé", { checked: me.admin, disabled: !me.admin, note: adminNote });
    // Ports : une ligne par port, adresse d'écoute au choix (127.0.0.1, 0.0.0.0, adresse nommée).
    // Un port hôte déjà publié sur la même adresse (ou sur 0.0.0.0) est signalé en rouge et
    // remplacé par le premier port voisin libre, modifiable.
    sel.ports = [];
    const usedPorts = all.flatMap((o) => (o.ports || []).map((q) => ({ ...q, by: o.name })));
    for (const p of c.ports || []) {
      const e = {};
      const busy = (ip, n) => [...usedPorts, ...sel.ports.filter((x) => x !== e).map((x) => ({ ...x.p, ip: x.ip.value, host: +x.host.value, by: "un autre port de cette instance" }))]
        .find((q) => portClash({ ...p, ip, host: n }, q));
      const suggest = () => { for (let n = p.host; n <= 65535; n++) if (!busy(e.ip.value, n)) { e.host.value = String(n); return; } };
      const noteEl = h("span", {});
      const refresh = () => {
        const cur = busy(e.ip.value, +e.host.value);
        const moved = +e.host.value !== p.host && busy(e.ip.value, p.host);
        noteEl.replaceChildren(...(cur ? [h("span", { class: "badge bad" }, "port déjà utilisé"), ` ${hostAddr({ ip: e.ip.value, host: +e.host.value })}/${p.proto} publié par ${cur.by}`]
          : moved ? [h("span", { class: "badge bad" }, "port déjà utilisé"), ` ${p.host}/${p.proto} publié par ${moved.by} ; port voisin libre proposé`]
            : me.admin ? [] : [adminNote]));
      };
      e.p = p;
      e.host = h("input", { type: "number", class: "tn-port", min: "1", max: "65535", value: String(p.host), "aria-label": "Port hôte", oninput: refresh });
      // Changement d'adresse : port d'origine repris s'il y est libre, sinon premier voisin libre.
      e.ip = ipSelect(p.ip, () => { suggest(); refresh(); });
      sel.ports.push(e);
      suggest();
      const value = h("span", { class: "tn-portval" }, e.ip, " : ", e.host, ` → ${p.container}/${p.proto}`);
      e.cb = line("Port publié", value, { checked: me.admin, disabled: !me.admin, note: noteEl });
      e.ip.disabled = e.host.disabled = !me.admin;
      e.cb.addEventListener("change", () => { e.ip.disabled = e.host.disabled = !e.cb.checked; });
      refresh();
    }
    for (const n of c.networks || []) {
      const cur = (nets || []).find((x) => x.name === n.name);
      const ok = cur && cur.usable;
      (sel.nets = sel.nets || []).push([n.name, line(`Réseau ${n.name}`, n.subnet || "partagé", { checked: ok, disabled: !ok,
        note: !cur ? [h("span", { class: "badge bad" }, "réseau supprimé"), " non repris"]
          : !ok ? [h("span", { class: "badge bad" }, "non utilisable"), " réseau propre d'une instance ou d'un autre compte"] : "" })]);
    }
    if (c.internet) sel.internet = line("Accès Internet", "autorisé (réseau propre)", { checked: me.admin, disabled: !me.admin, note: adminNote });
    if ((c.mounts || []).length) {
      sel.mounts = line("Volumes supplémentaires", c.mounts.map((m) => `${m.source}:${m.target}${m.readOnly ? ":ro" : ""}`).join(", "), {
        checked: false, disabled: !me.admin, note: me.admin ? "partagés avec " + inst.name + " s'ils sont repris" : adminNote });
    }
  }
  const body = h("div", {},
    h("label", {}, "Nom de la nouvelle instance"), name, h("div", { class: "hint" }, "Minuscules, chiffres et tirets."),
    h("label", {}, "Description"), desc,
    h("label", {}, "Repris du snapshot"),
    h("div", { class: "tablewrap" }, h("table", { class: "tn-table tn-new" }, h("tbody", {}, rows))),
    !c ? h("div", { class: "banner warn" }, "Snapshot sans configuration enregistrée : seul le système de fichiers est repris.") : null,
    h("div", { class: "hint" }, `L'instance ${inst.name} n'est pas touchée. La nouvelle instance a son propre réseau et démarre aussitôt.`),
    err);
  const dlg = modal(`Restaurer dans une nouvelle instance · ${inst.name} au ${fmtDate(sn.created)}`, body, (d) => {
    const go_ = h("button", { class: "primary", onclick: async () => {
      err.textContent = "";
      go_.disabled = true; go_.textContent = "Création…";
      const on = (cb) => !!(cb && cb.checked && !cb.disabled);
      try {
        await api("POST", "/api/instances", {
          name: name.value.trim(), description: desc.value, snapshot: sn.ref,
          memoryMB: +rMem.value, cpus: +rCpus.value, pids: +rPids.value,
          tools: c ? (c.tools && c.tools.length ? c.tools : me.defaultTools) : inst.tools,
          root: on(sel.root), forward: on(sel.forward), internet: on(sel.internet),
          ports: sel.ports.filter((e) => on(e.cb)).map((e) => ({ ...e.p, ip: e.ip.value, host: +e.host.value })),
          networks: (sel.nets || []).filter(([, cb]) => on(cb)).map(([n]) => n),
          mounts: on(sel.mounts) ? c.mounts : undefined,
        });
        d.close();
        toast(`Instance ${name.value.trim()} créée depuis le snapshot du ${fmtDate(sn.created)}`);
      } catch (e) { err.textContent = e.message; go_.disabled = false; go_.textContent = "Créer l'instance"; }
    } }, "Créer l'instance");
    return [h("button", { onclick: () => d.close() }, "Annuler"), go_];
  });
  dlg.classList.add("tn-new-dialog");
}

// preset.snapshot : snapshot de départ (clonage) ; preset.from : instance dont reprendre ressources et outils.
function createInstanceDialog(done, preset = {}) {
  const from = preset.from;
  const name = h("input", { placeholder: from ? `${from.name}-copie` : "dev", required: true, pattern: "[a-z][a-z0-9-]{0,30}" });
  // Source : une distribution (image de base) ou un snapshot (y compris d'une instance supprimée).
  const snapLabel = (sn) => `${sn.instance} · ${fmtDate(sn.created)}${sn.note ? " · " + sn.note : ""} (${sn.distro || "?"})`;
  const snapGroup = h("optgroup", { label: "Snapshots" });
  const distro = h("select", { "aria-label": "Source" }, me.distros.map((d) => h("option", { value: "d:" + d }, d)), snapGroup);
  if (preset.snapshot) {
    snapGroup.append(h("option", { value: "s:" + preset.snapshot.ref }, snapLabel(preset.snapshot)));
    distro.value = "s:" + preset.snapshot.ref;
  }
  const srcHint = h("div", { class: "hint" });
  const paintSrc = () => {
    srcHint.textContent = distro.value.startsWith("s:")
      ? "Le système de fichiers du snapshot (paquets installés, /home/agent) est repris ; /work est choisi ci-dessous, il n'est pas dans le snapshot."
      : "Image de base de la distribution.";
  };
  distro.addEventListener("change", paintSrc);
  paintSrc();
  api("GET", "/api/snapshots").then((r) => {
    const keep = distro.value;
    const list = (r.snapshots || []).filter((sn) => !preset.snapshot || sn.ref !== preset.snapshot.ref);
    snapGroup.append(...list.map((sn) => h("option", { value: "s:" + sn.ref }, snapLabel(sn))));
    snapGroup.hidden = !snapGroup.children.length;
    distro.value = keep;
  }).catch(() => { snapGroup.hidden = !snapGroup.children.length; });
  const desc = h("input", { placeholder: "À quoi sert cette instance (facultatif)", value: from ? from.description || "" : "" });
  const L = me.limits;
  const mem = resInput(from ? from.memoryMB : Math.min(2048, L.maxMemoryMB), L.minMemoryMB, L.maxMemoryMB, 256, "Mémoire (Mo)");
  const cpus = resInput(from ? from.cpus : Math.min(2, L.maxCPUs), L.minCPUs, L.maxCPUs, 0.5, "CPU");
  const pids = resInput(from ? from.pids : 512, L.minPids, L.maxPids, 32, "Processus max");
  const tools = me.tools.map((t) => h("input", { type: "checkbox", value: t, checked: (from ? from.tools : me.defaultTools).includes(t) }));
  const root = me.admin ? h("input", { type: "checkbox" }) : null;
  const err = h("div", { class: "err" });
  // Volume de travail : nouveau volume (tous) ; reprise d'un volume libre ou dossier de l'hôte (admins).
  const wkName = h("code", {}, from ? "laboxpilot-<nom>-work" : "laboxpilot-dev-work");
  const syncName = () => { wkName.textContent = `laboxpilot-${name.value.trim() || "<nom>"}-work`; };
  name.addEventListener("input", syncName);
  const wkKind = h("select", { "aria-label": "Volume de travail" }, h("option", { value: "new" }, "Nouveau volume"));
  const wkVol = h("select", { "aria-label": "Volume existant" });
  const wkSub = h("input", { placeholder: "projets/dev", "aria-label": "Sous-dossier de WORK_ROOT" });
  const wkRoot = h("code", {});
  const wkNew = h("div", { class: "hint" }, "Volume Docker ", wkName, " créé pour l'instance.");
  const wkReuse = h("div", { hidden: true }, wkVol, h("div", { class: "hint" }, "Volume d'une instance supprimée sans purge : ses fichiers sont repris tels quels."));
  const wkBind = h("div", { hidden: true }, h("div", { class: "wk-bind" }, wkRoot, h("span", {}, "/"), wkSub),
    h("div", { class: "hint" }, "Dossier de l'hôte : il doit exister et appartenir à l'uid 1000 (agent). Il n'est jamais effacé, même avec la purge."));
  const paintWk = () => { wkNew.hidden = wkKind.value !== "new"; wkReuse.hidden = wkKind.value !== "volume"; wkBind.hidden = wkKind.value !== "bind"; };
  wkKind.addEventListener("change", paintWk);
  if (me.admin) {
    api("GET", "/api/volumes").then((v) => {
      if (v.free && v.free.length) {
        wkKind.append(h("option", { value: "volume" }, `Reprendre un volume existant (${v.free.length})`));
        wkVol.replaceChildren(...v.free.map((n) => h("option", { value: n }, n)));
      }
      if (v.workRoot) {
        wkKind.append(h("option", { value: "bind" }, "Dossier de l'hôte (WORK_ROOT)"));
        wkRoot.textContent = v.workRoot;
      }
    }).catch(() => {});
  }
  const workReq = () => wkKind.value === "volume" ? { type: "volume", source: wkVol.value }
    : wkKind.value === "bind" ? { type: "bind", source: wkSub.value.trim() } : undefined;
  const body = h("div", {},
    h("label", {}, "Nom"), name, h("div", { class: "hint" }, "Minuscules, chiffres et tirets."),
    h("label", {}, "Source"), distro, srcHint,
    h("label", {}, "Description"), desc,
    h("div", { class: "row2" }, h("div", {}, h("label", {}, "Mémoire (Mo)"), mem), h("div", {}, h("label", {}, "CPU"), cpus), h("div", {}, h("label", {}, "Processus max"), pids)),
    h("label", {}, "Volume de travail (/work)"), me.admin ? wkKind : null, wkNew, wkReuse, wkBind,
    h("label", {}, "Outils MCP activés"),
    h("div", { class: "checks" }, me.tools.map((t, k) => h("label", { class: "inline" }, tools[k], h("code", {}, t)))),
    h("div", { class: "hint" }, "Conteneur durci : sans privilèges, sans capacités, utilisateur non-root, fichiers dans /work."),
    root ? [h("label", {}, "Accès root"), h("label", { class: "inline" }, root, "Autoriser les commandes en root (apt install…)"),
      h("div", { class: "hint" }, "Désactivé par défaut. Ajoute au conteneur les capacités nécessaires à apt (CHOWN, DAC_OVERRIDE, FOWNER, SETUID, SETGID…) ; "
        + "l'utilisateur agent reste sans privilèges, root passe par la console root ou exec avec as_root, chaque usage est journalisé.")] : null,
    err);
  modal(preset.snapshot ? `Nouvelle instance depuis ${preset.snapshot.instance}` : "Nouvelle instance", body, (d) => {
    const go_ = h("button", { class: "primary", onclick: async () => {
      err.textContent = "";
      go_.disabled = true; go_.textContent = "Création…";
      try {
        const src = distro.value;
        await api("POST", "/api/instances", {
          name: name.value.trim(), description: desc.value,
          distro: src.startsWith("d:") ? src.slice(2) : undefined,
          snapshot: src.startsWith("s:") ? src.slice(2) : undefined,
          memoryMB: +mem.value, cpus: +cpus.value, pids: +pids.value,
          tools: tools.filter((c) => c.checked).map((c) => c.value),
          root: !!(root && root.checked),
          work: workReq(),
        });
        d.close(); toast("Instance créée"); done();
      } catch (e) { err.textContent = e.message; go_.disabled = false; go_.textContent = "Créer"; }
    } }, "Créer");
    return [h("button", { onclick: () => d.close() }, "Annuler"), go_];
  });
}

// --- Connexion d'un assistant (client MCP) --------------------------------------------------
/* laBoxPilot n'authentifie qu'avec un jeton Bearer (en-tête Authorization). Les modes
   d'authentification des clients ont été vérifiés sur la documentation des éditeurs en
   décembre 2026 ; un client qui n'accepte qu'OAuth est marqué « unsupported ». */

const TOKEN_PH = "<JETON>";

const MCP_CLIENTS = [
  { id: "claude-code", group: "Anthropic", label: "Claude Code (terminal)",
    steps: (u, n, t) => ["Dans un terminal :",
      { code: `claude mcp add --transport http ${n} ${u} --header "Authorization: Bearer ${t}"` }] },
  { id: "claude-app", group: "Anthropic", label: "claude.ai, Claude Desktop, mobile (connecteur personnalisé)",
    steps: (u, n, t) => ["Paramètres › Connecteurs › Ajouter un connecteur personnalisé.",
      "Nom :", { code: n }, "URL du serveur MCP distant :", { code: u },
      "Authentification par en-tête de requête (pas OAuth).", "En-tête :", { code: "Authorization" },
      "Valeur :", { code: `Bearer ${t}` }],
    note: "Les appels partent des serveurs d'Anthropic (160.79.104.0/21) : l'URL doit être joignable depuis Internet. En offre Team ou Enterprise, seul un propriétaire ajoute le connecteur et le jeton sert alors à toute l'organisation." },
  { id: "chatgpt", group: "OpenAI", label: "ChatGPT (application)", unsupported: true,
    note: "Non compatible pour l'instant : ChatGPT n'accepte pour un serveur MCP personnalisé que OAuth ou aucune authentification, sans clé d'API ni en-tête. laBoxPilot ne fournit que des jetons Bearer. Utiliser Codex ou l'API Responses." },
  { id: "codex", group: "OpenAI", label: "Codex (CLI, extension IDE)",
    steps: (u, n, t) => ["Le jeton reste dans une variable d'environnement, jamais dans la configuration :",
      { code: `export LABOXPILOT_TOKEN="${t}"` },
      { code: `codex mcp add ${n} --url ${u} --bearer-token-env-var LABOXPILOT_TOKEN` },
      "Équivalent dans ~/.codex/config.toml :",
      { code: `[mcp_servers.${n}]\nurl = "${u}"\nbearer_token_env_var = "LABOXPILOT_TOKEN"` }] },
  { id: "openai-api", group: "OpenAI", label: "API Responses (outil MCP distant)",
    steps: (u, n, t) => ["Outil à placer dans le tableau tools de la requête :",
      { code: JSON.stringify({ type: "mcp", server_label: n, server_url: u, headers: { Authorization: `Bearer ${t}` } }, null, 2) }],
    note: "Les appels partent des serveurs d'OpenAI : l'URL doit être joignable depuis Internet." },
  { id: "lechat", group: "Mistral", label: "Le Chat / Vibe (connecteur personnalisé)",
    steps: (u, n, t) => ["Connecteurs › Ajouter un connecteur › Connecteur MCP personnalisé (réservé aux administrateurs de l'espace).",
      "Nom (lettres et chiffres) :", { code: n.replace(/[^A-Za-z0-9]/g, "") }, "URL du serveur :", { code: u },
      "Le mode d'authentification est détecté : choisir le jeton HTTP Bearer et coller :", { code: t }],
    note: "Les appels partent des serveurs de Mistral : l'URL doit être joignable depuis Internet. La détection du mode Bearer n'a pas encore été essayée avec laBoxPilot." },
  { id: "vibe-cli", group: "Mistral", label: "Mistral Vibe (CLI)",
    steps: (u, n, t) => ["Dans le config.toml de Vibe :",
      { code: `[[mcp_servers]]\nname = "${n}"\ntransport = "streamable-http"\nurl = "${u}"\nheaders = { Authorization = "Bearer ${t}" }` }] },
  { id: "gemini", group: "Google", label: "Gemini CLI",
    steps: (u, n, t) => ["Dans un terminal :",
      { code: `gemini mcp add --transport http --header "Authorization: Bearer ${t}" ${n} ${u}` }] },
  { id: "vscode", group: "Autres", label: "VS Code (Copilot)",
    steps: (u, n, t) => ["Dans .vscode/mcp.json. VS Code demande le jeton au premier démarrage et le conserve chiffré :",
      { code: JSON.stringify({ servers: { [n]: { type: "http", url: u, headers: { Authorization: "Bearer ${input:laboxpilot-token}" } } },
        inputs: [{ type: "promptString", id: "laboxpilot-token", description: "Jeton laBoxPilot", password: true }] }, null, 2) }] },
  { id: "generic", group: "Autres", label: "Autre client (Cursor, Windsurf…, format mcpServers)",
    steps: (u, n, t) => ["Transport Streamable HTTP (réponses JSON, pas de flux SSE), en-tête Authorization: Bearer. Format mcpServers courant :",
      { code: JSON.stringify({ mcpServers: { [n]: { url: u, headers: { Authorization: `Bearer ${t}` } } } }, null, 2) }] },
];

/* Sélecteur de client et instructions pour une instance. setSecret() remplace <JETON>. */
function clientGuide(instance) {
  let secret = null;
  const saved = localStorage.getItem("lbp.mcpClient");
  const groups = [...new Set(MCP_CLIENTS.map((c) => c.group))];
  const pick = h("select", { "aria-label": "Assistant ou client MCP" }, groups.map((g) => h("optgroup", { label: g },
    MCP_CLIENTS.filter((c) => c.group === g).map((c) => h("option", { value: c.id, selected: c.id === saved }, c.label)))));
  const out = h("div", { class: "client-guide" });
  function draw() {
    const c = MCP_CLIENTS.find((x) => x.id === pick.value) || MCP_CLIENTS[0];
    if (c.unsupported) { out.replaceChildren(h("div", { class: "banner warn" }, c.note)); return; }
    const steps = c.steps(mcpURL(instance), `laboxpilot-${instance}`, secret || TOKEN_PH);
    // Libellé court finissant par « : » suivi d'une valeur : une ligne « libellé | valeur ».
    const items = [];
    for (let k = 0; k < steps.length; k++) {
      const s = steps[k], nx = steps[k + 1];
      if (typeof s === "string" && s.endsWith(":") && s.length <= 40 && nx && typeof nx !== "string") {
        items.push(h("div", { class: "kv" }, h("span", {}, s.slice(0, -1).trim()), cmdBox(nx.code))); k++;
      } else items.push(typeof s === "string" ? h("p", {}, s) : cmdBox(s.code));
    }
    // replaceChildren n'aplatit pas les tableaux et écrit « null » : liste à plat, sans vides.
    out.replaceChildren(...[
      ...items,
      c.note ? h("p", { class: "muted" }, c.note) : null,
      secret ? null : h("p", { class: "muted" }, `${TOKEN_PH} sera remplacé par le jeton une fois créé.`),
    ].filter(Boolean));
  }
  pick.addEventListener("change", () => { localStorage.setItem("lbp.mcpClient", pick.value); draw(); });
  draw();
  const el = h("div", {}, h("label", {}, "Assistant / client MCP"), pick, out);
  el.setSecret = (s) => { secret = s; draw(); };
  el.pick = pick; el.out = out; // pour une mise en page à part (fenêtre « Assistant »)
  return el;
}

function connectDialog(inst) {
  const out = h("div", {});
  const ttl = h("select", { "aria-label": "Durée de validité" }, [["24", "24 heures"], ["168", "7 jours"], ["720", "30 jours"], ["0", "Sans expiration"]].map(([v, l]) => h("option", { value: v }, l)));
  const name = h("input", { value: `assistant-${inst.name}`, "aria-label": "Nom du jeton" });
  const err = h("div", { class: "err" });
  const guide = clientGuide(inst.name);
  // Jetons existants qui donnent accès à l'instance, révocables ici (propriétaire ou administrateur).
  const msg = h("div", { class: "err" });
  const report = {
    clear() { msg.textContent = ""; msg.className = "err"; },
    notice(t) { msg.textContent = t; msg.className = "hint"; },
    error(t) { msg.textContent = t; msg.className = "err"; },
  };
  let created = null; // jeton créé dans cette fenêtre : sa révocation efface le secret affiché
  const mk = h("button", { class: "primary", onclick: async () => {
    err.textContent = "";
    try {
      const r = await api("POST", "/api/tokens", { name: name.value, instances: [inst.name], ttlHours: +ttl.value });
      mk.disabled = true;
      created = r.token && r.token.id;
      out.replaceChildren(h("div", { class: "kv secret-kv" }, h("span", {}, "Jeton (affiché une seule fois)"), cmdBox(r.secret, "secret")));
      guide.setSecret(r.secret);
      toks.reload().catch((e) => report.error(e.message));
    } catch (e) { err.textContent = e.message; }
  } }, "Créer le jeton");
  const toks = tokenList((t) => t.scope.includes(inst.name) || t.scope.includes("*"), report, "Aucun jeton pour cette instance.", (t) => {
    if (created && t.id === created) { created = null; out.replaceChildren(); guide.setSecret(null); mk.disabled = false; }
  });
  toks.reload().catch((e) => report.error(e.message));
  // Une seule page : client, puis jeton (nom, durée, création sur une ligne), puis la marche à
  // suivre (le point d'entrée y figure déjà), puis les jetons existants.
  const body = h("div", {},
    h("div", { class: "conn-grid" },
      h("div", { class: "conn-client" }, h("label", {}, "Assistant / client MCP"), guide.pick),
      h("div", {}, h("label", {}, "Nom du jeton"), name),
      h("div", {}, h("label", {}, "Validité"), ttl),
      h("div", { class: "conn-mk" }, mk)),
    h("p", { class: "muted hint" }, "Jeton limité à cette instance (Streamable HTTP, en-tête Bearer)."),
    err, out, guide.out,
    h("h3", { class: "tok-title" }, "Jetons de cette instance"), msg, toks.list);
  modal(`Connecter un assistant à « ${inst.name} »`, body, (d) => [h("button", { onclick: () => d.close() }, "Fermer")]).classList.add("connect");
}

function cmdBox(text, cls) {
  return h("div", { class: "cmd " + (cls || "") }, text, h("button", { class: "small", onclick: () => copy(text) }, "Copier"));
}

function secretBlock(instance, secret) {
  let guide = null;
  if (instance) { guide = clientGuide(instance); guide.setSecret(secret); }
  return h("div", {},
    h("div", { class: "banner warn" }, "Copiez ce jeton maintenant : il ne sera plus jamais affiché."),
    h("label", {}, "Jeton"), cmdBox(secret, "secret"), guide);
}

// --- Jetons (onglet Jetons MCP des Paramètres) -------------------------------------------------

// Liste des jetons (une ligne par jeton, façon jetons/partages d'upandown) avec révocation :
// onglet Jetons MCP des Paramètres (tous les jetons visibles) et fenêtre « Assistant » d'une
// instance (jetons qui y donnent accès). report : { clear, notice, error }.
function tokenList(keep, report, empty = "Aucun jeton.", onRevoke = () => {}) {
  const list = h("ul", { class: "rows" }, h("li", { class: "muted empty" }, "Chargement…"));
  async function reload() {
    const items = (await api("GET", "/api/tokens")).filter(keep);
    if (!items.length) { list.replaceChildren(h("li", { class: "muted empty" }, empty)); return; }
    list.replaceChildren(...items.map((t) => {
      const expired = t.expires && new Date(t.expires) < new Date();
      const all = t.scope.includes("*");
      return h("li", {}, icon("key", 18),
        h("div", { class: "grow" },
          h("div", {}, h("strong", {}, t.name), " ",
            t.scope.map((sc) => h("span", { class: "badge acc" }, sc === "*" ? "toutes les instances" : sc)),
            expired ? h("span", { class: "badge bad" }, "expiré") : null),
          h("small", { class: "muted" }, [
            t.ownerName && !t.mine ? `créé par ${t.ownerName}` : null,
            t.created ? `créé le ${fmtDate(t.created)}` : null,
            t.expires ? (expired ? `expiré le ${fmtDate(t.expires)}` : `expire le ${fmtDate(t.expires)}`) : "sans expiration",
            t.lastUsed ? `utilisé ${ago(t.lastUsed)}` : "jamais utilisé",
          ].filter(Boolean).join(" · "))),
        h("button", { class: "icon-btn danger", title: "Révoquer", "aria-label": `Révoquer ${t.name}`, onclick: async () => {
          const what = all ? " Il donne accès à toutes les instances : toutes sont coupées pour ce client." : t.scope.length > 1 ? ` Il donne aussi accès à : ${t.scope.join(", ")}.` : "";
          if (await confirmBox("Révoquer ce jeton ?", `« ${t.name} » cessera immédiatement de fonctionner.${what}`, "Révoquer")) {
            report.clear();
            try { await api("DELETE", `/api/tokens/${t.id}`); report.notice("Jeton révoqué."); onRevoke(t); } catch (e) { report.error(e.message); }
            reload().catch((e) => report.error(e.message));
          }
        } }, icon("trash", 18)));
    }));
  }
  return { list, reload };
}

async function createTokenDialog(done) {
  const insts = await api("GET", "/api/instances");
  const name = h("input", { placeholder: "assistant-poste", required: true });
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
/* Affichage repris de LogStream (vLab-BZH/logstream, web/app.js) : une ligne par événement en
   police à chasse fixe, badges de source et de résultat, colonne de codes, mots-clés colorés,
   densité normale ou compacte, suivi en direct (tail -f) par Server-Sent Events. Tout est
   construit en DOM (textContent), sans chaîne HTML. */

const TOOL_LABEL = {
  "ui:instance.create": "création d'instance", "ui:instance.start": "démarrage", "ui:instance.stop": "arrêt",
  "ui:instance.remove": "suppression d'instance", "ui:instance.root": "accès root",
  "ui:instance.ports": "ports publiés",
  "ui:token.create": "création de jeton", "ui:token.revoke": "révocation de jeton",
  "ui:user.create": "création de compte", "ui:user.update": "modification de compte", "ui:user.delete": "suppression de compte",
  "ui:console.open": "console ouverte", "ui:console.close": "console fermée", "ui:console.watch": "console observée",
  "ui:console.kill": "console coupée", "ui:console.attach": "console rattachée", "ui:console.detach": "console détachée",
  "ui:console.take": "main reprise sur une console", "ui:recording.view": "session relue", "ui:recording.delete": "session supprimée",
};
const MCP_TOOLS = ["exec", "read_file", "write_file", "list_dir"];

/* Mots-clés colorés, par priorité décroissante (le premier gagne en cas de chevauchement,
   comme dans LogStream). code : badge de la colonne « codes ». */
// Mot entier, frontières Unicode (\b de JavaScript ignore les lettres accentuées : « dépassé »).
const word = (src, flags = "giu") => new RegExp(`(?<![\\p{L}\\p{N}_])(?:${src})(?![\\p{L}\\p{N}_])`, flags);
const LOG_TAGS = [
  { name: "erreur", color: "#fca5a5", code: "ERR",
    re: word("erreurs?|errors?|échecs?|echec|failed|failure|fatal|panic|denied|refusée?s?|interdite?s?|forbidden|unauthorized|introuvables?|not found|no such file|timeout|timed out|dépassée?s?|expirée?s?|corrompue?s?|killed|oom") },
  { name: "root", color: "#fdba74", code: "RT", re: word("as_root|root|sudo|su -") },
  { name: "jeton", color: "#c4b5fd", code: "TK", re: word("lbp_[A-Za-z0-9_-]+|jetons?|tokens?|bearer") },
  { name: "commande sensible", color: "#fde68a", code: "!",
    re: word("rm -[a-z]*[rf][a-z]*|apt(?:-get)? (?:install|remove|purge)|dpkg -i|chmod|chown|mkfs|dd if=|curl|wget|systemctl|kill(?:all)?|shutdown|reboot|iptables|nft") },
  { name: "outil MCP", color: "#93c5fd", re: word(MCP_TOOLS.join("|"), "gu") },
  { name: "chemin /work", color: "#99f6e4", re: /(?<![\w/])\/work(?:\/[^\s"',;)]*)?/gu },
  { name: "succès", color: "#86efac", re: word("ok|succès|success|créée?s?|démarrée?s?|activée?s?|terminée?s?") },
];

function debounce(fn, ms) {
  let t = null;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

const JOURNAL_MAX = 2000; // lignes gardées à l'écran en direct
const journalPrefs = {
  get(k, def) { try { return localStorage.getItem("lbp.journal." + k) || def; } catch { return def; } },
  set(k, v) { try { localStorage.setItem("lbp.journal." + k, v); } catch { /* stockage indisponible */ } },
};

// Texte noir ou blanc lisible sur un fond donné (repris de LogStream).
function textOn(hex) {
  const n = parseInt(hex.slice(1), 16);
  const yiq = (((n >> 16) & 255) * 299 + ((n >> 8) & 255) * 587 + (n & 255) * 114) / 1000;
  return yiq >= 150 ? "#111827" : "#ffffff";
}
const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// Teinte stable (0-359) d'un nom : une couleur par instance.
function hueOf(name) {
  let x = 0;
  for (const ch of String(name)) x = (x * 31 + ch.codePointAt(0)) >>> 0;
  return x % 360;
}

/* Colore les mots-clés de text dans el. Les plages qui se chevauchent : la première
   trouvée dans l'ordre de priorité gagne (algorithme de LogStream, rendu en DOM). */
function highlightInto(el, text, matchers) {
  text = String(text ?? "");
  const spans = [];
  matchers.forEach((m, prio) => {
    m.re.lastIndex = 0;
    let x;
    while ((x = m.re.exec(text)) !== null) {
      if (x[0] === "") { m.re.lastIndex++; continue; }
      spans.push({ s: x.index, e: x.index + x[0].length, prio, m });
    }
  });
  spans.sort((a, b) => a.s - b.s || a.prio - b.prio);
  let pos = 0;
  for (const sp of spans) {
    if (sp.s < pos) continue;
    if (sp.s > pos) el.append(text.slice(pos, sp.s));
    const mk = h("mark", { class: sp.m.cls || "tag", title: sp.m.name || null }, text.slice(sp.s, sp.e));
    if (sp.m.color) { mk.style.background = sp.m.color; mk.style.color = textOn(sp.m.color); }
    el.append(mk);
    pos = sp.e;
  }
  if (pos < text.length) el.append(text.slice(pos));
}

// Codes des mots-clés présents (3 badges au plus, sinon 2 et « +N », tout dans l'infobulle).
function codesOf(text) {
  const found = [];
  for (const m of LOG_TAGS) {
    if (!m.code) continue;
    m.re.lastIndex = 0;
    if (m.re.test(text)) found.push(m);
  }
  if (!found.length) return null;
  const shown = found.length > 3 ? found.slice(0, 2) : found;
  return h("span", { title: found.map((m) => `${m.code} ${m.name}`).join("\n") },
    shown.map((m) => h("b", {}, m.code)), found.length > 3 ? h("b", { class: "more" }, "+" + (found.length - 2)) : null);
}

// Message d'une ligne : la commande pour exec, le chemin pour les fichiers, sinon clé=valeur.
function eventMessage(e) {
  const a = e.args || {};
  let msg;
  if (e.tool === "exec") {
    msg = (a.as_root ? "# " : "$ ") + (a.command ?? "");
    const extra = [a.cwd && a.cwd !== "/work" ? "cwd=" + a.cwd : "", a.as_root ? "as_root" : ""].filter(Boolean);
    if (extra.length) msg += "   (" + extra.join(", ") + ")";
  } else if (MCP_TOOLS.includes(e.tool)) {
    msg = a.path || "/work";
    if (a.bytes != null) msg += `   (${a.bytes} octets)`;
  } else {
    msg = Object.entries(a).filter(([, v]) => v !== "" && v != null && !(Array.isArray(v) && !v.length))
      .map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : v}`).join("  ");
  }
  if (e.error) msg += (msg ? "  → " : "") + e.error;
  return msg;
}

function fmtDuration(ms) {
  if (ms < 1000) return ms + " ms";
  if (ms < 60000) return (ms / 1000).toLocaleString("fr-FR", { maximumFractionDigits: 1 }) + " s";
  return `${Math.floor(ms / 60000)} min ${Math.round((ms % 60000) / 1000)} s`;
}

function fmtLogTime(s) {
  const d = new Date(s);
  if (isNaN(d)) return [String(s || "—"), ""];
  const p = (n, w = 2) => String(n).padStart(w, "0");
  return [`${p(d.getDate())}/${p(d.getMonth() + 1)} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`, "." + p(d.getMilliseconds(), 3)];
}

function eventRow(e, isNew, matchers) {
  const ui = e.tool.startsWith("ui:");
  const exit = e.exitCode != null && e.exitCode !== 0;
  const sev = !e.ok ? "err" : exit ? "warning" : "ok";
  const [t, ms] = fmtLogTime(e.time);
  const msg = eventMessage(e);
  const msgEl = h("div", { class: "msg" });
  highlightInto(msgEl, msg, matchers);
  if (e.durationMs) msgEl.append(h("span", { class: "dur" }, " · " + fmtDuration(e.durationMs)));
  const who = e.user ? e.user : e.tokenName ? "⚿ " + e.tokenName : "?";
  const inst = h("span", { class: "inst" + (e.instance ? " hue" : ""), title: e.instance || "" }, e.instance || "—");
  if (e.instance) inst.style.setProperty("--h", hueOf(e.instance));
  const row = h("article", { class: `row sev-${sev} src-${ui ? "ui" : "mcp"}${isNew ? " new" : ""}`, tabindex: "0" },
    h("b", { class: "src-badge", title: ui ? "action de l'interface" : "appel MCP d'un assistant" }, ui ? "UI" : "MCP"),
    h("time", { title: fmtDate(e.time) }, t, h("span", { class: "ms" }, ms)),
    h("span", { class: "sev" }, !e.ok ? "erreur" : exit ? "sortie " + e.exitCode : "ok"),
    inst,
    h("span", { class: "who", title: e.user ? "compte " + e.user + " (interface)" : "jeton " + (e.tokenName || "?") }, who),
    h("span", { class: "act", title: e.tool }, TOOL_LABEL[e.tool] || e.tool),
    h("span", { class: "codes" }, codesOf(msg)),
    msgEl);
  row._event = e;
  return row;
}

function toggleDetails(row) {
  const open = row.classList.toggle("open");
  const old = row.querySelector(".raw");
  if (old) old.remove();
  if (open) row.querySelector(".msg").append(h("div", { class: "raw" }, JSON.stringify(row._event, null, 2)));
}

// Interrupteur à options (densité, taille), comme les réglages Interface de LogStream.
function segmented(options, value, onPick) {
  const box = h("div", { class: "segsw", role: "radiogroup" });
  for (const [v, label] of options) {
    box.append(h("button", { type: "button", role: "radio", "aria-checked": String(v === value), "data-v": v,
      onclick: () => {
        for (const b of box.children) b.setAttribute("aria-checked", String(b.dataset.v === v));
        onPick(v);
      } }, label));
  }
  return box;
}

async function viewAudit(main) {
  const state = { rows: [], pending: [], live: journalPrefs.get("live", "1") === "1", es: null, retry: null, closed: false };
  const list = h("div", { class: "loglist" });
  const empty = h("div", { class: "empty" }, "Rien pour l'instant.");
  const count = h("span", { class: "muted count" });
  const conn = h("span", { class: "conn" });
  const pill = h("button", { class: "newpill hidden", onclick: () => { flushPending(); main.scrollTo({ top: 0, behavior: "smooth" }); } });
  const q = h("input", { type: "search", class: "q", placeholder: "Filtrer (texte, instance, jeton…)", spellcheck: "false" });
  const errorsOnly = h("input", { type: "checkbox" });
  const liveBtn = h("button", { class: "live", title: "Suivi en direct (comme tail -f)", onclick: () => setLive(!state.live) },
    h("span", { class: "dot" }), "En direct");

  const logs = h("div", { class: "logs card" }, list, empty);
  const applyDensity = (v) => { logs.dataset.density = v; journalPrefs.set("density", v); };
  const applySize = (v) => { logs.dataset.size = v; journalPrefs.set("size", v); };
  applyDensity(journalPrefs.get("density", "normal"));
  applySize(journalPrefs.get("size", "m"));

  main.append(
    h("div", { class: "head" }, h("h1", {}, "Journal d'activité"), h("div", { class: "spacer" }), conn, liveBtn),
    h("p", { class: "muted" }, "Actions de l'interface et appels MCP des assistants, du plus récent au plus ancien, suivis en direct. Le contenu des fichiers n'est jamais conservé. Clic sur une ligne : détail brut."),
    h("div", { class: "logbar" }, q,
      h("label", { class: "check" }, errorsOnly, "Erreurs seulement"),
      h("div", { class: "spacer" }), count,
      h("span", { class: "grp" }, h("span", { class: "muted" }, "Densité"),
        segmented([["normal", "Normale"], ["compact", "Compacte"]], logs.dataset.density, applyDensity)),
      h("span", { class: "grp" }, h("span", { class: "muted" }, "Taille"),
        segmented([["s", "S"], ["m", "M"], ["l", "L"]], logs.dataset.size, applySize))),
    pill, logs);

  // Filtre : texte libre (tous les champs) et erreurs seulement ; les termes cherchés sont surlignés.
  let matchers = LOG_TAGS;
  function compile() {
    const words = q.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    matchers = LOG_TAGS.concat(words.map((w) => ({ re: new RegExp(escapeRe(w), "giu"), cls: "hit" })));
    return words;
  }
  let words = compile();
  const visible = (e) => {
    if (errorsOnly.checked && e.ok && !(e.exitCode != null && e.exitCode !== 0)) return false;
    if (!words.length) return true;
    const hay = [e.instance, e.user, e.tokenName, e.tool, TOOL_LABEL[e.tool], eventMessage(e)].join(" ").toLowerCase();
    return words.every((w) => hay.includes(w));
  };
  function updateCount() {
    const shown = list.childElementCount;
    count.textContent = shown === state.rows.length ? `${shown} événement${shown > 1 ? "s" : ""}` : `${shown} / ${state.rows.length} événements`;
    empty.classList.toggle("hidden", shown > 0);
    empty.textContent = state.rows.length ? "Aucun événement ne correspond au filtre." : "Rien pour l'instant.";
  }
  function renderList() {
    list.replaceChildren(...state.rows.filter(visible).map((e) => eventRow(e, false, matchers)));
    updateCount();
  }
  function prependRows(rows) { // rows : du plus récent au plus ancien
    if (!rows.length) return;
    const frag = document.createDocumentFragment();
    for (const e of rows) if (visible(e)) frag.append(eventRow(e, true, matchers));
    list.prepend(frag);
    state.rows = rows.concat(state.rows);
    while (state.rows.length > JOURNAL_MAX) state.rows.pop();
    while (list.childElementCount > JOURNAL_MAX) list.lastElementChild.remove();
    updateCount();
  }
  function flushPending() {
    if (!state.pending.length) return;
    prependRows(state.pending);
    state.pending = [];
    pill.classList.add("hidden");
  }
  const onFilter = debounce(() => { words = compile(); renderList(); }, 150);
  q.addEventListener("input", onFilter);
  errorsOnly.addEventListener("change", renderList);
  list.addEventListener("click", (ev) => {
    const row = ev.target.closest(".row");
    if (row && !getSelection().toString()) toggleDetails(row);
  });
  list.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" && ev.target.classList.contains("row")) toggleDetails(ev.target);
  });

  // Nouveaux événements : en haut si la liste est en haut, sinon une pastille « N nouveaux ».
  const onScroll = debounce(() => { if (main.scrollTop <= 80) flushPending(); }, 150);
  main.addEventListener("scroll", onScroll, { passive: true });

  function setConn(cls, text) { conn.className = "conn " + cls; conn.textContent = text; }
  function setLive(on) {
    state.live = on;
    journalPrefs.set("live", on ? "1" : "0");
    liveBtn.classList.toggle("on", on);
    connect();
  }
  function disconnect() {
    clearTimeout(state.retry);
    if (state.es) { state.es.close(); state.es = null; }
  }
  function connect() {
    disconnect();
    if (state.closed) return; // vue quittée
    if (!state.live) {
      setConn("", "en pause");
      flushPending();
      return;
    }
    const es = new EventSource("/api/audit/stream?n=500");
    state.es = es;
    setConn("", "connexion…");
    // Chaque (re)connexion commence par un instantané : la liste repart de zéro, sans trou ni doublon.
    es.addEventListener("snapshot", (ev) => {
      setConn("ok", "connecté");
      state.rows = JSON.parse(ev.data) || [];
      state.pending = [];
      pill.classList.add("hidden");
      renderList();
    });
    es.onmessage = (ev) => {
      const e = JSON.parse(ev.data);
      if (main.scrollTop > 80) {
        state.pending = [e].concat(state.pending).slice(0, JOURNAL_MAX);
        const n = state.pending.length;
        pill.textContent = n > 1 ? `↑ ${n} nouveaux événements` : "↑ 1 nouvel événement";
        pill.classList.remove("hidden");
      } else {
        prependRows([e]);
      }
    };
    es.onerror = () => {
      if (es.readyState !== EventSource.CLOSED) { setConn("ko", "reconnexion…"); return; } // le navigateur réessaie seul
      // Refus HTTP (session expirée, 5xx) : le navigateur abandonne. On vérifie la session
      // (api() renvoie à la connexion sur 401) puis on réessaie un peu plus tard.
      setConn("ko", "déconnecté, nouvel essai…");
      es.close();
      state.retry = setTimeout(() => api("GET", "/api/audit?n=1").then(connect, () => { state.retry = setTimeout(connect, 10000); }), 3000);
    };
  }

  cleanup = () => { state.closed = true; disconnect(); main.removeEventListener("scroll", onScroll); };
  liveBtn.classList.toggle("on", state.live);
  if (state.live) connect();
  else {
    setConn("", "en pause");
    state.rows = await api("GET", "/api/audit?n=500");
    renderList();
  }
}

// Paramètres › Général : systemctl3.py côté serveur (récupéré au démarrage, copié dans les conteneurs à
// l'activation de systemctl). État du cache, empreinte, vérification et dernière version publiée.
function systemctlCacheSection() {
  const box = h("div", {}, h("p", { class: "muted" }, "Chargement…"));
  const when = (t) => t && !t.startsWith("0001") ? new Date(t).toLocaleString("fr-FR") : null;
  function paint(st) {
    const state = st.valid ? h("span", { class: "badge ok" }, "à jour et utilisable")
      : st.cached ? h("span", { class: "badge warn" }, "empreinte incorrecte") : h("span", { class: "badge" }, "absent");
    let latest = h("span", { class: "muted" }, "non vérifiée");
    if (st.latestError) latest = h("span", { class: "muted" }, "illisible : " + st.latestError);
    else if (st.latest) latest = st.latest === st.version ? h("span", {}, st.latest + " (identique)")
      : h("span", { class: "badge warn" }, `${st.latest} publiée : laBoxPilot fige ${st.version} (version et sha256 dans le code et les Dockerfile)`);
    const btn = h("button", { class: "primary", onclick: async () => {
      btn.disabled = true; btn.textContent = "Vérification…";
      try { paint(await api("POST", "/api/admin/systemctl/check")); } catch (e) { toast(e.message); btn.disabled = false; btn.textContent = "Vérifier maintenant"; }
    } }, "Vérifier maintenant");
    box.replaceChildren(...[
      kv([
        ["État", state],
        ["Version", h("code", {}, "docker-systemctl-replacement " + st.version)],
        ["sha256 attendu", h("code", { class: "wrap" }, st.sha256)],
        st.cached && !st.valid ? ["sha256 du cache", h("code", { class: "wrap" }, st.actual)] : null,
        st.cached ? ["Récupéré le", `${when(st.fetched)} · ${Math.round(st.size / 1024)} Kio`] : null,
        st.file ? ["Cache", h("code", { class: "wrap" }, st.file)] : null,
        ["Dernière version publiée", latest],
        when(st.checked) ? ["Vérifié le", when(st.checked)] : null,
      ]),
      st.error ? h("p", { class: "warn-box" }, st.error) : null,
      h("p", { class: "hint" }, "Récupéré par le serveur au démarrage depuis " + st.url + ", vérifié par son sha256, puis copié dans le conteneur "
        + "quand on active systemctl sur une instance qui ne l'a pas. « Vérifier maintenant » relit le fichier, le récupère à nouveau s'il manque "
        + "ou ne correspond pas, et interroge GitHub pour la dernière version publiée."),
      h("div", { class: "cfg-actions" }, btn)].filter(Boolean));
  }
  api("GET", "/api/admin/systemctl").then(paint, (e) => box.replaceChildren(h("p", { class: "warn-box" }, e.message)));
  return h("div", { class: "cfg-section" }, h("h3", {}, "systemctl de remplacement"), box);
}

// --- Paramètres (roue crantée de la barre du haut) ---------------------------------------------
/* Comme les Paramètres d'upandown et d'Excalicloud : fenêtre modale à onglets. Mon compte et
   Jetons MCP pour tous ; Général (réglages du serveur, lecture seule) et Utilisateurs pour les administrateurs.
   Même mise en forme que la configuration d'instance (dialog.settings). */

const SETTINGS_TABS = [
  { id: "account", label: "Mon compte", icon: "user" },
  { id: "tokens", label: "Jetons MCP", icon: "key" },
  { id: "general", label: "Général", icon: "info", admin: true },
  { id: "users", label: "Utilisateurs", icon: "users", admin: true, badge: () => me.pending },
  { id: "addresses", label: "Adresses", icon: "globe", admin: true },
  { id: "maintenance", label: "Maintenance", icon: "trash", admin: true },
];

// À propos : version, construction, moteur Docker et caractéristiques de laBoxPilot (GET /api/about).
const ABOUT_FEATURES = [
  ["box", "Instances Docker durcies (Debian, Ubuntu), ressources modifiables à chaud"],
  ["bot", "Point d'entrée MCP par instance, jetons limités à l'instance"],
  ["topology", "Topologie live (réseaux façon NSX, ports, volumes), export Excalidraw"],
  ["history", "Snapshots automatiques, Time navigator et restauration"],
  ["terminal", "Consoles web persistantes, enregistrées et rejouables"],
  ["journal", "Journal d'audit chaîné (SHA-256), suivi en direct"],
];
async function aboutDialog() {
  let a;
  try { a = await api("GET", "/api/about"); } catch (e) { toast(e.message); return; }
  const gib = (b) => `${(b / (1 << 30)).toFixed(1).replace(".", ",")} Gio`;
  const up = (() => {
    const m = Math.max(0, Math.round((Date.now() - new Date(a.started)) / 60000));
    return m < 60 ? `${m} min` : m < 2880 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${Math.floor(m / 1440)} j ${Math.floor((m % 1440) / 60)} h`;
  })();
  const auth = { none: "aucune (reverse proxy)", local: "comptes locaux", oidc: "OIDC", both: "comptes locaux + OIDC" }[a.mode] || a.mode;
  const d = a.docker;
  const rows = [
    ["laBoxPilot", [
      ["Version", a.version + (a.version === "dev" ? " (construction locale)" : "")],
      ["Révision", a.commit],
      ["Construit le", a.buildDate],
      ["Démarré", `${fmtDate(a.started)} (depuis ${up})`],
      ["Go", `${a.go} · ${a.platform}`],
      ["Authentification", auth],
      ["URL publique", a.publicUrl],
      ["MCP", `${(me.publicUrl || location.origin).replace(/\/$/, "")}/mcp/<instance> · protocole ${a.mcpProtocols[0]} (et ${a.mcpProtocols.slice(1).join(", ")})`],
      ["systemctl", a.systemctl],
      ["Distributions", (a.distros || []).join(", ")],
      ["Instances", String(a.instances)],
    ]],
    ["Hôte Docker", d ? [
      ["Docker Engine", d.version],
      ["Système", d.os],
      ["Noyau", [d.kernel, d.arch].filter(Boolean).join(" · ")],
      ["Ressources", `${d.cpus} vCPU · ${gib(d.memBytes)}`],
      ["Stockage", d.storage],
    ] : [["Docker", "informations indisponibles"]]],
  ];
  const text = rows.map(([t, l]) => [`[${t}]`, ...l.filter(([, v]) => v).map(([k, v]) => `${k} : ${v}`)].join("\n")).join("\n\n");
  modal("À propos de laBoxPilot", [
    h("div", { class: "about-head" }, h("img", { src: "/favicon.svg", alt: "" }),
      h("div", {}, h("div", { class: "about-name" }, "laBoxPilot ", h("span", { class: "muted" }, a.version === "dev" ? "dev" : "v" + a.version)),
        h("div", { class: "muted hint" }, "Machines de travail jetables et isolées pour assistants IA, pilotées par MCP."))),
    h("a", { class: "about-vblog", href: "https://vblog.io", target: "_blank", rel: "noopener", title: "vBlog.io" },
      h("span", { class: "muted hint" }, "Un projet"), h("span", { class: "about-vblog-logo", role: "img", "aria-label": "vBlog.io" })),
    h("ul", { class: "about-feat" }, ABOUT_FEATURES.map(([ic, t]) => h("li", {}, icon(ic, 16), h("span", {}, t)))),
    ...rows.map(([t, l]) => h("section", { class: "about-sec" }, h("h3", {}, t),
      h("dl", { class: "about-dl" }, l.filter(([, v]) => v).flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])))),
    h("p", { class: "muted hint" }, `Licence ${a.license} · `, h("a", { href: a.source, target: "_blank", rel: "noopener" }, "code source"),
      " · ", h("a", { href: a.source + "/src/branch/main/doc/fonctions.md", target: "_blank", rel: "noopener" }, "guide des fonctions")),
  ], (dlg) => [
    h("button", { onclick: () => copy(text) }, "Copier les informations"),
    h("button", { class: "primary", onclick: () => dlg.close() }, "Fermer"),
  ]).classList.add("about");
}

function settingsDialog(tab = "account") {
  if (!SETTINGS_TABS.some((t) => t.id === tab && (!t.admin || me.admin))) tab = "account";
  const dlg = h("dialog", { class: "settings", "aria-label": "Paramètres" });
  const nav = h("nav", { class: "tabs", role: "tablist" });
  const msg = h("div", { class: "cfg-msg", hidden: true, onclick: () => { msg.hidden = true; } });
  const body = h("div", { class: "settings-body" });
  let changed = false;
  const ctx = {
    error(e) { msg.className = "cfg-msg error"; msg.textContent = e; msg.hidden = false; },
    notice(t) { msg.className = "cfg-msg notice"; msg.textContent = t; msg.hidden = false; },
    clear() { msg.hidden = true; },
    // Comptes modifiés : /api/me relu (compteur « à valider »), barre du haut redessinée à la fermeture.
    async changed() { changed = true; try { await loadMe(); } catch { /* sans effet */ } paintNav(); },
  };
  function paintNav() {
    nav.replaceChildren(...SETTINGS_TABS.filter((t) => !t.admin || me.admin).map((t) => {
      const n = t.badge && t.badge();
      return h("button", {
        role: "tab", "aria-selected": String(tab === t.id), class: tab === t.id ? "on" : "",
        onclick: () => { tab = t.id; ctx.clear(); paint(); },
      }, icon(t.icon, 16), h("span", {}, t.label), n ? h("span", { class: "badge warn" }, n) : null);
    }));
  }
  function paint() { paintNav(); body.replaceChildren(SETTINGS_RENDER[tab](ctx)); }
  dlg.append(
    h("div", { class: "dh" }, h("h2", {}, "Paramètres"),
      h("button", { class: "icon-btn", onclick: () => dlg.close(), "aria-label": "Fermer", title: "Fermer (Échap)" }, "✕")),
    nav, msg, body);
  dlg.addEventListener("close", () => { dlg.remove(); if (changed) render(); });
  document.body.append(dlg);
  paint();
  dlg.showModal();
  return dlg;
}

// Maintenance : éléments orphelins de laBoxPilot sur l'hôte Docker, purge d'une sélection.
const ORPHAN_KINDS = [
  { kind: "instance", title: "Instances sans conteneur", hint: "Le conteneur a disparu hors de laBoxPilot. La purge retire l'instance de la liste ; ses volumes et snapshots deviennent orphelins (à purger ensuite)." },
  { kind: "container", title: "Conteneurs sans instance", hint: "Reste d'une création ou d'une suppression interrompue." },
  { kind: "snapshot", title: "Snapshots d'instances supprimées", hint: "Ils permettent de recréer l'instance (Nouvelle instance › Source). Aucun snapshot sur lequel tourne une instance n'est proposé." },
  { kind: "volume", title: "Volumes sans instance", hint: "Volumes laboxpilot-* montés par aucune instance existante. Un volume /work contient les fichiers de travail : sa suppression est définitive." },
  { kind: "network", title: "Réseaux propres d'instances supprimées", hint: "" },
  { kind: "shared", title: "Réseaux partagés inutilisés", hint: "Aucune instance n'y est reliée ; décochés par défaut, ils peuvent être préparés à l'avance." },
];

function maintenanceTab(ctx) {
  const box = h("div", {}, h("p", { class: "muted" }, "Analyse de l'hôte Docker…"));
  const purgeBtn = h("button", { class: "danger", disabled: true }, "Purger la sélection");
  const rescan = h("button", { onclick: () => load() }, "Analyser à nouveau");
  let boxes = [];
  const count = () => {
    const n = boxes.filter(([cb]) => cb.checked).length;
    purgeBtn.disabled = !n;
    purgeBtn.textContent = n ? `Purger la sélection (${n})` : "Purger la sélection";
  };
  async function load() {
    ctx.clear();
    let r;
    try { r = await api("GET", "/api/admin/orphans"); } catch (e) { box.replaceChildren(h("div", { class: "err" }, e.message)); return; }
    const list = r.orphans || [];
    boxes = [];
    if (!list.length) {
      box.replaceChildren(h("div", { class: "banner ok mt-ok" }, "Rien à nettoyer : aucun élément orphelin."));
      count();
      return;
    }
    const total = list.reduce((a, o) => a + (o.size > 0 ? o.size : 0), 0);
    box.replaceChildren(h("p", { class: "muted" }, `${list.length} élément${list.length > 1 ? "s" : ""} orphelin${list.length > 1 ? "s" : ""}`
      + (total ? ` · snapshots : ${fmtSize(total)} de couches` : "") + "."),
      ...ORPHAN_KINDS.filter((k) => list.some((o) => o.kind === k.kind)).map((k) => {
        const items = list.filter((o) => o.kind === k.kind);
        const all = h("input", { type: "checkbox", "aria-label": "Tout sélectionner", onchange: () => {
          for (const [cb, o] of boxes) if (o.kind === k.kind) cb.checked = all.checked;
          count();
        } });
        const rows = items.map((o) => {
          const cb = h("input", { type: "checkbox", checked: o.suggested, onchange: () => { all.checked = items.every((x) => boxes.find(([, y]) => y === x)[0].checked); count(); } });
          boxes.push([cb, o]);
          return h("tr", {}, h("td", {}, cb),
            h("td", {}, h("code", {}, o.name), h("div", { class: "hint" }, o.detail)),
            h("td", { class: "num" }, o.size >= 0 ? fmtSize(o.size) : ""),
            h("td", { class: "num muted" }, o.created ? fmtDate(o.created) : ""));
        });
        all.checked = items.every((o) => o.suggested);
        return cfgSection(`${k.title} (${items.length})`,
          h("table", { class: "orphans" }, h("thead", {}, h("tr", {}, h("th", {}, all), h("th", {}, "Élément"), h("th", { class: "num" }, "Taille"), h("th", { class: "num" }, "Date"))),
            h("tbody", {}, rows)),
          k.hint ? h("p", { class: "hint" }, k.hint) : null);
      }));
    count();
  }
  purgeBtn.addEventListener("click", async () => {
    const sel = boxes.filter(([cb]) => cb.checked).map(([, o]) => o);
    const vols = sel.filter((o) => o.kind === "volume").length;
    const ok = await confirmBox(`Purger ${sel.length} élément${sel.length > 1 ? "s" : ""} ?`,
      "Suppression définitive sur l'hôte Docker" + (vols ? `, y compris ${vols} volume${vols > 1 ? "s" : ""} et leurs fichiers` : "")
      + ". L'inventaire est refait juste avant : un élément redevenu utilisé est ignoré. Chaque suppression est inscrite au journal.", "Purger");
    if (!ok) return;
    purgeBtn.disabled = true; purgeBtn.textContent = "Purge…";
    try {
      const r = await api("POST", "/api/admin/orphans/purge", { items: sel.map((o) => ({ kind: o.kind, name: o.name })) });
      const bad = (r.results || []).filter((x) => !x.ok);
      await load();
      if (bad.length) ctx.error(`${sel.length - bad.length} purgé(s), ${bad.length} en échec : ` + bad.map((x) => `${x.name} (${x.error})`).join(" ; "));
      else ctx.notice(`${sel.length} élément${sel.length > 1 ? "s" : ""} purgé${sel.length > 1 ? "s" : ""}.`);
    } catch (e) { ctx.error(e.message); count(); }
  });
  load();
  return h("div", {},
    h("p", { class: "muted" }, "Éléments de laBoxPilot restés sur l'hôte Docker sans instance pour s'en servir : snapshots et volumes d'instances supprimées sans purge, "
      + "réseaux et conteneurs abandonnés. Seuls les objets créés par laBoxPilot sont examinés."),
    box,
    h("div", { class: "cfg-actions" }, rescan, purgeBtn),
    tracesSection(ctx));
}

// Maintenance : purge du journal d'activité et des enregistrements de sessions de console.
function tracesSection(ctx) {
  const auditCb = h("input", { type: "checkbox", checked: true });
  const recCb = h("input", { type: "checkbox", checked: true });
  const auditInfo = h("span", { class: "muted" }), recInfo = h("span", { class: "muted" });
  const btn = h("button", { class: "danger" }, "Purger les traces");
  let t = null;
  const sync = () => { btn.disabled = !t || !(auditCb.checked || (t.console && recCb.checked)); };
  const paint = (v) => {
    t = v;
    auditInfo.textContent = `(${v.auditEntries} entrée${v.auditEntries > 1 ? "s" : ""} · ${fmtSize(v.auditBytes)})`;
    if (!v.console) { recCb.checked = false; recCb.disabled = true; recInfo.textContent = "(consoles désactivées)"; }
    else recInfo.textContent = `(${v.recordings} session${v.recordings > 1 ? "s" : ""} · ${fmtSize(v.recordingsBytes)}`
      + (v.running ? ` · ${v.running} en cours, gardée${v.running > 1 ? "s" : ""}` : "") + ")";
    sync();
  };
  const load = () => api("GET", "/api/admin/traces").then(paint, (e) => ctx.error(e.message));
  auditCb.addEventListener("change", sync);
  recCb.addEventListener("change", sync);
  btn.addEventListener("click", async () => {
    const a = auditCb.checked, r = t.console && recCb.checked;
    const what = [a ? "le journal d'activité" : null, r ? "les enregistrements des sessions de console terminées" : null].filter(Boolean).join(" et ");
    const ok = await confirmBox("Purger les traces ?",
      `Suppression définitive de ${what}. ` + (a ? "La chaîne de hachage du journal repart de zéro ; sa première entrée trace cette purge. " : "")
      + "Les sessions de console en cours ne sont pas touchées.", "Purger");
    if (!ok) return;
    ctx.clear();
    btn.disabled = true; btn.textContent = "Purge…";
    try {
      const res = await api("POST", "/api/admin/traces/purge", { audit: a, recordings: r });
      const p = res.purged || {};
      ctx.notice([a ? `${p.auditEntries || 0} entrée(s) du journal supprimée(s)` : null,
        r ? `${p.recordings || 0} enregistrement(s) supprimé(s) (${fmtSize(p.freedBytes || 0)})` : null].filter(Boolean).join(", ") + ".");
      paint(res.traces);
    } catch (e) { ctx.error(e.message); load(); }
    btn.textContent = "Purger les traces";
  });
  load();
  return cfgSection("Journal et sessions",
    h("p", { class: "hint" }, "Pour repartir à zéro : vide le journal d'activité (actions de l'interface et appels MCP) et supprime les enregistrements des sessions de console (vue Sessions)."),
    h("div", {}, h("label", { class: "inline" }, auditCb, "Journal d'activité", auditInfo)),
    h("div", {}, h("label", { class: "inline" }, recCb, "Enregistrements des sessions de console", recInfo)),
    h("div", { class: "cfg-actions" }, btn));
}

// Adresses d'exposition : adresses IP de l'hôte nommées, proposées avec 127.0.0.1 et 0.0.0.0
// pour publier un port d'instance.
function hostAddrsTab(ctx) {
  const rows = h("tbody", {});
  const read = () => [...rows.children].map((tr) => tr._read());
  const addRow = (a = {}, focus = false) => {
    const name = h("input", { value: a.name || "", placeholder: "LAN", maxlength: "32", "aria-label": "Nom" });
    const ip = h("input", { value: a.ip || "", placeholder: "192.168.1.10", class: "mono", "aria-label": "Adresse IP" });
    const tr = h("tr", {}, h("td", {}, name), h("td", {}, ip),
      h("td", {}, h("button", { class: "small", "aria-label": "Retirer cette adresse", onclick: () => { tr.remove(); paintDetected(); } }, "✕")));
    tr._read = () => ({ name: name.value.trim(), ip: ip.value.trim() });
    ip.addEventListener("input", () => paintDetected());
    rows.append(tr);
    if (focus) name.focus();
  };
  let found = null, foundAt = null;
  const detected = h("div", {});
  const paintDetected = () => {
    if (!found) return;
    const when = h("p", { class: "muted" }, foundAt ? `Détection du ${fmtDate(foundAt)}.` : "");
    if (!found.length) { detected.replaceChildren(when, h("p", { class: "muted" }, "Aucune adresse détectée en dehors de la boucle locale.")); return; }
    const have = new Set(read().map((a) => a.ip));
    detected.replaceChildren(when, h("table", { class: "addr-found" },
      h("thead", {}, h("tr", {}, h("th", {}, "Adresse"), h("th", {}, "Interface"), h("th", {}))),
      h("tbody", {}, found.map((d) => h("tr", {}, h("td", {}, h("code", {}, d.ip)),
        h("td", {}, d.iface || "?"),
        h("td", { class: "num" }, have.has(d.ip) ? h("span", { class: "muted" }, "dans la liste")
          : h("button", { class: "small", onclick: () => { addRow({ name: d.iface || "", ip: d.ip }); paintDetected(); } }, "Ajouter")))))));
  };
  const detect = h("button", { onclick: async () => {
    ctx.clear();
    detect.disabled = true; detect.textContent = "Détection…";
    try {
      found = (await api("POST", "/api/admin/host-addresses/detect")).detected || [];
      await loadHostAddrs(true);
      foundAt = hostAddrScan.at || null;
      paintDetected();
    } catch (e) { ctx.error(e.message); }
    detect.disabled = false; detect.textContent = "Détecter à nouveau";
  } }, "Détecter à nouveau");
  const save = h("button", { class: "primary", onclick: async () => {
    ctx.clear();
    try {
      await api("PUT", "/api/admin/host-addresses", { addresses: read().filter((a) => a.name || a.ip) });
      await loadHostAddrs(true);
      rows.replaceChildren(); hostAddrList.forEach((a) => addRow(a));
      paintDetected();
      ctx.notice("Adresses enregistrées.");
    } catch (e) { ctx.error(e.message); }
  } }, "Enregistrer");
  loadHostAddrs(true).then((l) => {
    l.forEach((a) => addRow(a));
    if (hostAddrScan.at) { found = hostAddrScan.detected || []; foundAt = hostAddrScan.at; }
    else detected.replaceChildren(h("p", { class: "muted" }, "Pas encore de détection (en cours au démarrage, ou désactivée par HOST_ADDR_DETECT=false)."));
    if (hostAddrScan.error) ctx.error(`Dernière détection en échec : ${hostAddrScan.error}`);
    paintDetected();
  });
  return h("div", {},
    h("p", { class: "muted" }, "Adresses proposées, avec 127.0.0.1 (hôte seulement) et 0.0.0.0 (toutes les interfaces), pour publier un port d'instance "
      + "(onglet Ports, restauration dans une nouvelle instance). Un port publié sur une adresse nommée n'écoute que sur cette interface de l'hôte."),
    h("table", { class: "addr-edit" }, h("thead", {}, h("tr", {}, h("th", {}, "Nom"), h("th", {}, "Adresse IP"), h("th", {}))), rows),
    h("button", { class: "small", onclick: () => addRow({}, true) }, "+ Ajouter une adresse"),
    cfgSection("Adresses de l'hôte",
      h("p", { class: "hint" }, "laBoxPilot tourne dans un conteneur et ne voit pas les interfaces de l'hôte. La détection, faite au démarrage, lance un conteneur jetable "
        + "dans le réseau de l'hôte (image d'instance, sans capacités, utilisateur nobody, lecture seule) qui lit /proc/net puis est supprimé. "
        + "Les ponts Docker (docker0, br-…) sont écartés. Les adresses détectées sont proposées telles quelles dans les sélecteurs ; les nommer ici les rend plus lisibles."),
      h("div", { class: "cfg-actions top" }, detect), detected),
    h("div", { class: "cfg-actions" }, save));
}

// Maximums de mémoire et de vCPU par instance : automatiques (hôte Docker : RAM - 10 %, tous les
// vCPU) ou réglés par un administrateur, jamais au-delà du physique. Appliqués sans redémarrage.
function limitsSection(ctx) {
  const L = me.limits, known = L.hostMemoryMB > 0;
  const mem = h("input", { type: "number", class: "res-in res-max", min: String(L.minMemoryMB), max: String(known ? L.hostMemoryMB : L.maxMemoryMB), step: "256",
    value: L.setMaxMemoryMB ? String(L.setMaxMemoryMB) : "", placeholder: `défaut : ${L.defaultMaxMemoryMB || L.maxMemoryMB}`, "aria-label": "Mémoire maximale (Mo)" });
  const cpus = h("input", { type: "number", class: "res-in res-max", min: String(L.minCPUs), max: String(known ? L.hostCPUs : L.maxCPUs), step: "0.5",
    value: L.setMaxCPUs ? String(L.setMaxCPUs) : "", placeholder: `défaut : ${L.defaultMaxCPUs || L.maxCPUs}`, "aria-label": "vCPU maximum" });
  const send = async (m, c) => {
    ctx.clear();
    try {
      me.limits = await api("PUT", "/api/admin/limits", { maxMemoryMB: m, maxCPUs: c });
      ctx.notice(`Maximums par instance : ${fmtMB(me.limits.maxMemoryMB)}, ${fmtCPU(me.limits.maxCPUs)} vCPU.`);
      mem.value = me.limits.setMaxMemoryMB ? String(me.limits.setMaxMemoryMB) : "";
      cpus.value = me.limits.setMaxCPUs ? String(me.limits.setMaxCPUs) : "";
      mem.placeholder = `défaut : ${me.limits.defaultMaxMemoryMB || me.limits.maxMemoryMB}`;
      cpus.placeholder = `défaut : ${me.limits.defaultMaxCPUs || me.limits.maxCPUs}`;
    } catch (e) { ctx.error(e.message); }
  };
  return cfgSection("Ressources maximales par instance",
    kv([
      ["Hôte Docker", known ? `${fmtMB(L.hostMemoryMB)}, ${L.hostCPUs} vCPU` : h("span", { class: "muted" }, "inconnu (Docker injoignable ou INFO=0 sur le proxy)")],
      known ? ["Automatique", `${fmtMB(L.autoMaxMemoryMB)} (RAM de l'hôte - 10 %), ${fmtCPU(L.autoMaxCPUs)} vCPU`] : null,
      L.envMaxMemoryMB || L.envMaxCPUs ? [".env", [L.envMaxMemoryMB ? `INSTANCE_MAX_MEMORY_MB=${L.envMaxMemoryMB}` : null, L.envMaxMemoryMB && L.envMaxCPUs ? " · " : null,
        L.envMaxCPUs ? `INSTANCE_MAX_CPUS=${L.envMaxCPUs}` : null, h("span", { class: "muted" }, " (remplace l'automatique)")]] : null,
      ["Mémoire maximale", [mem, " Mo"]],
      ["vCPU maximum", cpus],
    ]),
    h("p", { class: "hint" }, "Vide : valeur par défaut (INSTANCE_MAX_MEMORY_MB / INSTANCE_MAX_CPUS du .env s'ils sont renseignés, sinon automatique). Plafond : le physique de l'hôte. Les maximums bornent la création, la restauration et la modification à chaud "
      + "des ressources (onglet Ressources) ; les instances existantes au-delà ne sont pas touchées. Effet immédiat, sans redémarrage."),
    me.admin ? h("div", { class: "cfg-actions" },
      h("button", { onclick: () => send(0, 0) }, "Revenir au défaut"),
      h("button", { class: "primary", onclick: () => send(+mem.value || 0, +cpus.value || 0) }, "Enregistrer")) : null);
}

const SETTINGS_RENDER = {
  addresses: hostAddrsTab,
  maintenance: maintenanceTab,
  account(ctx) {
    const u = me.user;
    const conn = me.mode === "none" ? "Sans authentification intégrée" : u.provider === "oidc" ? `Fournisseur d'identité (${me.oidcName || "OIDC"})` : "Compte local";
    const out = h("div", {},
      kv([
        ["Nom", u.name],
        u.email ? ["Adresse e-mail", u.email] : null,
        ["Identifiant", h("code", {}, u.id)],
        ["Rôle", me.admin ? "Administrateur" : "Utilisateur"],
        ["Connexion", conn],
      ]));
    if (!me.canChangePassword) {
      if (u.provider === "oidc") out.append(h("p", { class: "hint" }, "Le nom, l'adresse et le mot de passe de ce compte sont gérés par le fournisseur d'identité."));
      return out;
    }
    const cur = h("input", { type: "password", autocomplete: "current-password" });
    const nw = h("input", { type: "password", autocomplete: "new-password", minlength: "10" });
    out.append(cfgSection("Mot de passe", h("form", { onsubmit: async (e) => {
      e.preventDefault(); ctx.clear();
      try { await api("POST", "/api/account/password", { current: cur.value, new: nw.value }); cur.value = nw.value = ""; ctx.notice("Mot de passe modifié."); }
      catch (ex) { ctx.error(ex.message); }
    } }, h("label", {}, "Mot de passe actuel"), cur, h("label", {}, "Nouveau mot de passe"), nw,
      h("div", { class: "hint" }, "10 caractères minimum."),
      h("div", { class: "cfg-actions" }, h("button", { class: "primary", type: "submit" }, "Changer le mot de passe")))));
    return out;
  },

  // Jetons d'accès MCP, présentés comme les jetons et partages d'upandown : une ligne par jeton.
  tokens(ctx) {
    const { list, reload } = tokenList(() => true, ctx);
    reload().catch((e) => ctx.error(e.message));
    return h("div", {},
      h("p", { class: "muted" }, "Un jeton donne à un client MCP (Claude, Codex, Mistral, Gemini, VS Code…) l'accès à des instances précises. "
        + "Il est stocké haché, n'est affiché qu'une fois, et ne peut gérer ni les jetons ni les comptes."),
      h("div", { class: "cfg-actions top" }, h("button", { class: "primary", onclick: () => createTokenDialog(reload) }, "+ Nouveau jeton")),
      list);
  },

  general(ctx) {
    const L = me.limits;
    const mode = { none: "aucune (réseau de confiance)", local: "comptes locaux", oidc: `OIDC (${me.oidcName || "SSO"})` }[me.mode] || me.mode;
    const reg = { open: "ouvertes", approval: "sur validation d'un administrateur", closed: "fermées" }[me.registration] || me.registration;
    return h("div", {},
      kv([
        ["Version", me.version || "?"],
        ["URL publique", h("code", { class: "wrap" }, me.publicUrl || location.origin)],
        ["Authentification", [mode, me.local && me.oidc ? " + comptes locaux" : ""]],
        me.local ? ["Inscriptions", reg] : null,
        ["Distributions", h("span", { class: "meta-badges" }, me.distros.map((d) => h("span", { class: "badge" }, d)))],
        ["Outils MCP", h("span", { class: "meta-badges" }, me.tools.map((t) => h("span", { class: "badge acc" }, t)))],
        ["Console web", me.console ? (me.recordInput ? "activée, frappes enregistrées" : "activée") : "désactivée"],
        ["Ressources d'instance", `${fmtMB(L.minMemoryMB)} à ${fmtMB(L.maxMemoryMB)}, ${fmtCPU(L.minCPUs)} à ${fmtCPU(L.maxCPUs)} vCPU`],
      ]),
      h("p", { class: "hint" }, "Réglages du serveur, lus au démarrage depuis l'environnement (.env) : les modifier demande de redémarrer laBoxPilot."),
      systemctlCacheSection(),
      limitsSection(ctx));
  },

  users(ctx) {
    const box = h("div", { class: "tablewrap" }, h("p", { class: "muted" }, "Chargement…"));
    async function reload() {
      const users = await api("GET", "/api/admin/users");
      box.replaceChildren(h("table", {},
        h("thead", {}, h("tr", {}, ["Compte", "Origine", "Rôle", "État", "Dernière connexion", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, users.map((u) => {
          const self = u.id === me.user.id;
          const patch = async (p) => {
            ctx.clear();
            try { await api("PATCH", `/api/admin/users/${u.id}`, p); await ctx.changed(); } catch (e) { ctx.error(e.message); }
            reload();
          };
          const role = h("select", { disabled: self, onchange: () => patch({ role: role.value }) },
            ["admin", "user"].map((r) => h("option", { value: r, selected: r === u.role }, r === "admin" ? "administrateur" : "utilisateur")));
          return h("tr", {},
            h("td", {}, h("strong", {}, u.name), h("div", { class: "muted" }, u.username || u.email || u.id)),
            h("td", {}, u.provider === "oidc" ? "SSO" : "local"),
            h("td", {}, role),
            h("td", {}, h("span", { class: "badge " + (u.status === "active" ? "ok" : u.status === "pending" ? "warn" : "bad") },
              { active: "actif", pending: "à valider", disabled: "désactivé" }[u.status] || u.status)),
            h("td", {}, ago(u.lastLogin)),
            h("td", { class: "row-actions" },
              u.status === "pending" ? h("button", { class: "small primary", onclick: () => patch({ status: "active" }) }, "Valider") : null,
              !self && u.status === "active" ? h("button", { class: "small", onclick: () => patch({ status: "disabled" }) }, "Désactiver") : null,
              !self && u.status === "disabled" ? h("button", { class: "small", onclick: () => patch({ status: "active" }) }, "Réactiver") : null,
              !self ? h("button", { class: "small danger", onclick: async () => {
                if (await confirmBox("Supprimer ce compte ?", `« ${u.name} » et tous ses jetons seront supprimés. Ses instances restent (visibles des administrateurs).`, "Supprimer")) {
                  try { await api("DELETE", `/api/admin/users/${u.id}`); await ctx.changed(); } catch (e) { ctx.error(e.message); }
                  reload();
                }
              } }, "Supprimer") : null));
        }))));
    }
    reload().catch((e) => ctx.error(e.message));
    return h("div", {},
      h("div", { class: "cfg-actions top" }, h("button", { class: "primary", onclick: () => createUserDialog(async () => { await ctx.changed(); reload(); }) }, "+ Nouveau compte")),
      box);
  },
};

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

function consoleParams() { return new URLSearchParams(location.search); }
function consoleAsRoot() { return consoleParams().get("root") === "1"; }

// Console : ouvre une session (/console/<instance>) ou s'y rattache (?session=<id>). La session vit
// sur le serveur : quitter la vue ne fait que la détacher, on la reprend depuis Sessions.
async function viewConsole(main, name) {
  const sid = consoleParams().get("session");
  await termSession(main, {
    title: `Console${consoleAsRoot() ? " root" : ""} : ${name}`, root: consoleAsRoot(), open: !sid,
    url: sid ? `/api/console/sessions/${encodeURIComponent(sid)}/attach` : `/api/instances/${encodeURIComponent(name)}/console`,
  });
}

// Supervision en direct, en lecture seule (administrateurs).
async function viewWatch(main, id) {
  await termSession(main, { title: "Supervision en direct", view: true, url: `/api/console/sessions/${encodeURIComponent(id)}/watch` });
}

const plain = (s) => String(s).replace(/[\x00-\x1f\x7f]/g, ""); // texte du serveur écrit dans le terminal

async function termSession(main, o) {
  await loadXterm();
  let sid = null, control = false, ended = null, opened = false;
  const status = h("span", { class: "badge warn" }, "connexion…");
  const rootBadge = h("span", { class: "badge bad" + (o.root ? "" : " hidden") }, "root");
  const takeBtn = h("button", { class: "small primary hidden", title: "Cet onglet reprend la saisie ; l'autre passe en lecture seule",
    onclick: () => send({ type: "take" }) }, "Prendre la main");
  const again = h("button", { class: "small primary hidden", onclick: () => render() }, "Se rattacher");
  const recBtn = h("button", { class: "small hidden", onclick: () => go(`/recordings/${sid}`) }, "Voir l'enregistrement");
  const kill = h("button", { class: "small danger", disabled: true, onclick: async () => {
    if (await confirmBox("Terminer cette session ?", "Le shell et les processus lancés dedans sont arrêtés. L'enregistrement est conservé.", "Terminer")) {
      try { await api("DELETE", `/api/console/sessions/${sid}`); } catch (e) { toast(e.message); }
    }
  } }, "Terminer");
  const leave = h("button", { class: "small", title: o.view ? "" : "La session continue sur le serveur : on s'y rattache depuis Sessions",
    onclick: () => go("/recordings") }, o.view ? "Retour" : "Détacher");
  const box = termPage(main, o.title, rootBadge, status, takeBtn, again, recBtn, leave, kill);
  const { term, fit } = newTerm({ cursorBlink: !o.view, disableStdin: !!o.view });
  // FitAddon mesure le parent du terminal sans retirer son padding (box-sizing: border-box) : le
  // terminal s'ouvre donc dans un hôte sans padding, sinon la dernière ligne déborde et est coupée.
  const host = h("div", { class: "termhost" });
  box.append(host);
  term.open(host);
  fit.fit();
  const q = o.open ? `?cols=${term.cols}&rows=${term.rows}${o.root ? "&root=1" : ""}` : "";
  const ws = new WebSocket(wsURL(o.url + q));
  ws.binaryType = "arraybuffer";
  function send(m) { if (ws.readyState === 1) ws.send(JSON.stringify(m)); }
  function paint() {
    if (ended != null || !opened) return;
    if (o.view) { status.className = "badge acc"; status.textContent = "en direct (lecture seule)"; }
    else if (control) { status.className = "badge ok"; status.textContent = "attachée, enregistrée"; }
    else { status.className = "badge warn"; status.textContent = "lecture seule : un autre onglet a la main"; }
    takeBtn.classList.toggle("hidden", !!o.view || control);
  }
  ws.onopen = () => { opened = true; paint(); };
  ws.onmessage = (e) => {
    if (typeof e.data !== "string") { term.write(new Uint8Array(e.data)); return; }
    let m;
    try { m = JSON.parse(e.data); } catch { return; }
    if (m.type === "hello") {
      sid = m.id;
      kill.disabled = false;
      rootBadge.classList.toggle("hidden", !m.root);
      // L'adresse désigne désormais la session : recharger la page ou y revenir s'y rattache.
      if (o.open) history.replaceState({}, "", `/console/${encodeURIComponent(m.instance)}?session=${encodeURIComponent(m.id)}${m.root ? "&root=1" : ""}`);
    } else if (m.type === "control") {
      control = !!m.control;
      if (control) { send({ type: "resize", cols: term.cols, rows: term.rows }); term.focus(); }
      else if (m.by) toast(`${m.by} a pris la main dans un autre onglet : celui-ci passe en lecture seule`);
    } else if (m.type === "end") {
      ended = m.reason || "session terminée";
    }
    paint();
  };
  ws.onclose = () => {
    takeBtn.classList.add("hidden");
    kill.disabled = true;
    status.className = "badge bad";
    if (ended != null) {
      status.textContent = "session terminée";
      leave.textContent = "Retour";
      recBtn.classList.toggle("hidden", !sid);
      term.write(`\r\n\x1b[2m[session terminée : ${plain(ended)}]\x1b[0m\r\n`);
    } else if (opened) {
      status.textContent = "déconnectée";
      again.classList.toggle("hidden", !!o.view || !sid);
      term.write("\r\n\x1b[33m[connexion perdue : la session continue sur le serveur]\x1b[0m\r\n");
    } else {
      status.textContent = o.open ? "connexion refusée" : "session introuvable";
      term.write(o.open ? "\r\n\x1b[31mConnexion impossible : l'instance est-elle démarrée, et avez-vous le droit d'y accéder ?\x1b[0m\r\n"
        : "\r\n\x1b[31mSession introuvable ou terminée : voir Sessions.\x1b[0m\r\n");
    }
  };
  term.onData((d) => { if (control && ws.readyState === 1) ws.send(utf8.encode(d)); });
  term.onResize(({ cols, rows }) => { if (control) send({ type: "resize", cols, rows }); });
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
      live.replaceChildren(h("h2", {}, "En cours"),
        h("p", { class: "muted hint" }, "Quitter une console ne la ferme pas : le shell et l'enregistrement continuent, on s'y rattache ici. "
          + "Un seul onglet a la main à la fois ; « Terminer » arrête le shell."),
        h("table", {},
        h("thead", {}, h("tr", {}, ["Instance", "Utilisateur", "Ouverte", "État", "Fermeture auto", ""].map((x) => h("th", {}, x)))),
        h("tbody", {}, sessions.map((s) => {
          const mine = s.user === me.user.id;
          return h("tr", {},
            h("td", {}, h("strong", {}, s.instance), s.root ? [" ", h("span", { class: "badge bad" }, "root")] : null),
            h("td", {}, s.userName || s.user),
            h("td", { title: fmtDate(s.start) }, ago(s.start)),
            h("td", {},
              s.attached ? h("span", { class: "badge ok", title: s.controller ? `la main : ${s.controller}` : "" }, s.attached > 1 ? `attachée (${s.attached} onglets)` : "attachée")
                : h("span", { class: "badge warn", title: fmtDate(s.detachedSince) }, `détachée ${ago(s.detachedSince)}`),
              s.watchers ? [" ", h("span", { class: "badge acc" }, `${s.watchers} superviseur${s.watchers > 1 ? "s" : ""}`)] : null),
            h("td", { title: s.closesAt ? fmtDate(s.closesAt) : "" }, s.closesAt ? `dans ${fmtDur(Math.max(0, (new Date(s.closesAt) - Date.now()) / 1000))}` : "-"),
            h("td", {},
              h("button", { class: "small primary", title: mine ? "" : `Session de ${s.userName || s.user} : vous prendrez la main`,
                onclick: () => go(`/console/${encodeURIComponent(s.instance)}?session=${encodeURIComponent(s.id)}${s.root ? "&root=1" : ""}`) }, "Se rattacher"), " ",
              me.admin && !mine ? [h("button", { class: "small", onclick: () => go(`/watch/${s.id}`) }, "Superviser"), " "] : null,
              h("button", { class: "small danger", onclick: async () => {
                if (await confirmBox("Terminer cette session ?", `La console de « ${s.userName || s.user} » sur ${s.instance} sera fermée (shell et processus lancés dedans).`, "Terminer")) {
                  try { await api("DELETE", `/api/console/sessions/${s.id}`); } catch (e) { toast(e.message); }
                  reload();
                }
              } }, "Terminer")));
        }))));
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
