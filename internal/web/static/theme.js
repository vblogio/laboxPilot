"use strict";
// Thème appliqué avant le premier rendu (évite un flash clair). Fichier séparé et chargé
// sans defer : la CSP « script-src 'self' » interdit le script en ligne d'upandown.
try {
  var t = localStorage.getItem("laboxpilot-theme");
  if (t === "dark" || t === "light") document.documentElement.dataset.theme = t;
  else if (matchMedia("(prefers-color-scheme: dark)").matches) document.documentElement.dataset.theme = "dark";
} catch (e) { /* stockage indisponible */ }
