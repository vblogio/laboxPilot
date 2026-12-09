# Composants tiers

- **Excalicloud** (MIT, vLab-BZH) : la structure du serveur MCP (`internal/mcp` : JSON-RPC 2.0, transport Streamable HTTP, négociation de version) et du magasin de jetons hachés (`internal/tokens`) sont adaptées d'Excalicloud.
- **Upandown** (MIT, vLab-BZH) : Dockerfile (distroless, non-root), compose (lecture seule, `cap_drop`), conventions de configuration.
- **xterm.js** 6.0.0 et son addon `fit` 0.11.0 (MIT, The xterm.js authors) : terminal de la console web, copiés tels quels depuis les paquets npm `@xterm/xterm` et `@xterm/addon-fit` dans `internal/web/static/vendor/` (licence : `LICENSE-xterm`). Seul composant tiers embarqué.

Le serveur Go n'utilise que la bibliothèque standard. Le proxy `tecnativa/docker-socket-proxy` est un composant externe lancé par le compose, il n'est pas redistribué ici.
