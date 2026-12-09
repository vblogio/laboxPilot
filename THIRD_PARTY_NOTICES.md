# Composants tiers

- **Excalicloud** (MIT, vLab-BZH) : la structure du serveur MCP (`internal/mcp` : JSON-RPC 2.0, transport Streamable HTTP, négociation de version) et du magasin de jetons hachés (`internal/tokens`) sont adaptées d'Excalicloud.
- **Upandown** (MIT, vLab-BZH) : Dockerfile (distroless, non-root), compose (lecture seule, `cap_drop`), conventions de configuration.

Le serveur n'utilise que la bibliothèque standard de Go. Le proxy `tecnativa/docker-socket-proxy` est un composant externe lancé par le compose, il n'est pas redistribué ici.
