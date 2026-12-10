# Composants tiers

- **Excalicloud** (MIT, vLab-BZH) : la structure du serveur MCP (`internal/mcp` : JSON-RPC 2.0, transport Streamable HTTP, négociation de version) et du magasin de jetons hachés (`internal/tokens`) sont adaptées d'Excalicloud.
- **Upandown** (MIT, vLab-BZH) : Dockerfile (distroless, non-root), compose (lecture seule, `cap_drop`), conventions de configuration.
- **Papicons** 0.2.3 (MIT, Association Papillon, icônes de Tom Things, <https://github.com/PapillonApp/papicons>) : tracés des icônes de la barre du haut (menu, paramètres, thème, déconnexion) repris d'upandown dans `internal/web/static/app.js`.
- **xterm.js** 6.0.0 et son addon `fit` 0.11.0 (MIT, The xterm.js authors) : terminal de la console web, copiés tels quels depuis les paquets npm `@xterm/xterm` et `@xterm/addon-fit` dans `internal/web/static/vendor/` (licence : `LICENSE-xterm`). Seul composant tiers embarqué sous forme de fichiers.

- **docker-systemctl-replacement** 1.7.1097 (EUPL-1.2, Guido U. Draheim, <https://github.com/gdraheim/docker-systemctl-replacement>) : `files/docker/systemctl3.py`, téléchargé tel quel (somme SHA-256 vérifiée) à la construction des images d'instances et installé en `/usr/bin/systemctl`. Il n'est pas dans ce dépôt ; les images construites le contiennent, non modifié, sous sa licence d'origine.

- **vBlogLib** v0.2.0 (MIT, Cédric, <https://gitea.vlab.bzh/vLab-BZH/vBlogLib>) : module Go `gitea.vlab.bzh/vLab-BZH/vBlogLib` (paquets `auth`, `stdapi`, `mcp`), téléchargé à la compilation (`go.sum`).

En dehors de vBlogLib, le serveur Go n'utilise que la bibliothèque standard. Le proxy `tecnativa/docker-socket-proxy` est un composant externe lancé par le compose, il n'est pas redistribué ici.
