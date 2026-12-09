# laBoxPilot : spécification préalable (v0.2, 2026-12-08)

Nom : **laBoxPilot** (validé par Cédric le 2026-12-08 ; camelCase assumé, clin d'œil aux développeurs). Identifiants en minuscules : dépôt `vLab-BZH/laboxpilot` (Gitea, privé au départ), binaire, module Go, image Docker. Le M1 est codé, le reste est à valider.

## 1. Objectif

Une petite plateforme auto-hébergée qui fournit à Claude (sessions desktop et cloud) des **environnements de travail isolés**, accessibles par **MCP**, et pilotés par une **interface web** :

- créer, arrêter, cloner, supprimer des instances, chacune dans son conteneur ;
- choisir la distribution de chaque instance (Ubuntu ou Debian) ;
- décider qui a accès à quoi (utilisateurs, groupes, jetons) ;
- décider quelles fonctions (outils MCP) sont disponibles sur chaque instance ;
- tout tracer dans un journal d'audit.

## 2. Architecture

```
Claude (desktop / cloud) --HTTPS--> [ Traefik / tunnel ]
                                        |
                          +-------------v--------------+
Navigateur --HTTPS------> |  laBoxPilot (un conteneur)     |
                          |  - API + UI web            |
                          |  - passerelle MCP          |
                          |  - authent (local / OIDC)  |
                          |  - droits + audit          |
                          +-------------+--------------+
                                        | API Docker (via socket proxy)
                       +----------------+----------------+
                       v                v                v
                 instance "dev"   instance "lab"   instance "test"
                 (debian 13)      (ubuntu 24.04)   (ubuntu 24.04)
                 conteneurs séparés, réseau et volume propres
```

- **Plan de contrôle** : un binaire Go sur la bibliothèque standard uniquement (aucune dépendance, comme upandown et excalicloud) et une UI React/Vite embarquée dans le binaire (`embed`), même socle que upandown, garage-ui et talosbuilder (charte `styles.css`, icônes PapIcons, tailles d'interface sobres, commandes équivalentes copiables sous les formulaires). Voir la section 12 pour le code repris.
- **Instances** : un conteneur par instance, créé et supervisé par le plan de contrôle via l'API Docker.
- **Passerelle MCP** : un endpoint par instance (`/mcp/<instance>`, Streamable HTTP), plus un shim stdio pour les sessions desktop. Le serveur n'expose à Claude que les outils autorisés pour cette instance et ce jeton.

## 3. Instances

| Élément | Choix |
|---|---|
| Distribution | Ubuntu 24.04 ou Debian 13 (liste extensible par un catalogue d'images dans les réglages) |
| Image | construite par nous (Dockerfile par distro) : utilisateur non-root, sudo optionnel, outils de base |
| Profils d'outils | base, node, python, go, docker-cli (cases à cocher à la création, appliquées dans l'image ou au premier démarrage) |
| Ressources | CPU, mémoire, PIDs, disque (limites par instance) |
| Espace de travail | volume nommé persistant, monté dans `/work` |
| Réseau | réseau dédié par instance, sortie internet autorisée, accès au LAN et aux autres instances refusé par défaut, liste blanche de destinations en option |
| Cycle de vie | créer, démarrer, arrêter, redémarrer, cloner, supprimer, snapshot et restauration du volume |
| Durée de vie | expiration optionnelle (instance jetable) |

## 4. Authentification

Modèle repris de upandown (`internal/auth`) : une seule session (cookie signé, revérifié à chaque requête, donc compte désactivé ou rôle modifié = effet immédiat), `AUTH_MODE` = `local`, `oidc`, `both` ou `none` (reverse proxy qui authentifie).

- **Locale** : comptes dans `data/`, mots de passe PBKDF2-SHA256, inscription `closed` / `approval` / `open` (modifiable dans l'UI), premier compte créé = administrateur ou `ADMIN_USER` / `ADMIN_PASSWORD`, limitation des tentatives de connexion.
- **OIDC** : `OIDC_ISSUER`, client id et secret (ou client public avec PKCE), `OIDC_ALLOWED_GROUPS` pour restreindre l'accès, `OIDC_ADMIN_GROUPS` / `OIDC_ADMIN_EMAILS` pour les administrateurs (synchronisés à chaque connexion), un e-mail identique d'un autre sujet ne fusionne jamais deux comptes. Les réglages OIDC modifiables dans l'UI et leurs garde-fous (secret jamais renvoyé, fournisseur injoignable refusé à l'activation) viennent de talosbuilder. Extension propre à laboxpilot : correspondance des groupes OIDC vers les rôles et les ACL d'instances.
- Les modes coexistent ; le local reste disponible en secours pour un administrateur.
- **Accès MCP**, de deux sortes, comme excalicloud (`internal/tokens`) :
  - **Jetons personnels** (`lbp_...`) : 256 bits, hachés SHA-256 dans `data/.tokens.json` (0600), affichés une fois, révocables, avec date de dernière utilisation. Ici on ajoute : portée limitée à certaines instances et expiration optionnelle.
  - **OAuth 2.1** pour les connecteurs claude.ai, Claude Desktop et mobile : enregistrement dynamique (RFC 7591), PKCE S256, rotation des jetons de rafraîchissement, page de consentement liée à la session de l'utilisateur. C'est ce qui rend l'accès **depuis le cloud** possible sans stocker de clé : on ajoute un connecteur personnalisé avec l'URL `https://<hôte>/mcp`. Un jeton ne peut pas gérer les jetons ni les comptes.

## 5. Droits

Deux niveaux.

**Rôles du plan de contrôle**

| Rôle | Peut |
|---|---|
| admin | tout : utilisateurs, groupes, réglages, catalogue d'images, toutes les instances |
| operator | créer et gérer ses instances, délivrer des jetons pour elles |
| viewer | consulter instances, journal, sans action |
| agent | pas d'accès UI, uniquement via jeton MCP |

**ACL par instance** : utilisateur ou groupe, avec un niveau (propriétaire, utilisateur, lecteur).

**Fonctions par instance** : chaque instance a sa liste d'outils MCP activés, et chaque jeton peut la restreindre davantage (principe du moindre privilège : le jeton ne peut jamais dépasser l'instance).

## 6. Fonctions (outils MCP)

Registre déclaratif : chaque fonction a un nom, un schéma de paramètres, un niveau de risque, un délai maximal et une limite de sortie. Activable ou non par instance.

| Fonction | Risque | Défaut |
|---|---|---|
| `exec` (commande avec timeout) | élevé | activée |
| `shell` (session persistante, visible en direct dans la console) | élevé | activée |
| `read_file`, `list_dir` (limités à `/work`) | faible | activée |
| `write_file`, `upload`, `download` | moyen | activée |
| `service_start/stop/logs` (processus d'arrière-plan) | moyen | activée |
| `install_packages` (apt) | moyen | activée |
| `snapshot`, `rollback` | moyen | activée |
| `expose_port` (publier un port de test) | moyen | désactivée |
| `docker` (socket Docker dans l'instance) | critique | désactivée |
| `ssh_gateway` (rebond vers une autre machine) | critique | désactivée |

**Fonctions personnalisées** (étape ultérieure) : un administrateur définit un outil nommé (script ou commande modèle avec paramètres typés) validé une fois, que l'agent appelle ensuite sans pouvoir en changer le corps. C'est ce qui permet de construire des capacités sur mesure sans donner un `exec` libre.

## 7. Interface web

Écrans (bandeau de gauche listant les instances, comme talosbuilder avec ses clusters) :

1. **Instances** : liste, état, distro, ressources, boutons de cycle de vie.
2. **Création** : fenêtre élargie sans barre de défilement, choix de la distro, profils, ressources, réseau, fonctions, avec le schéma de principe dynamique et les lignes `docker` équivalentes copiables sous les champs.
3. **Détail d'une instance** : état, journaux, terminal web (option), fichiers, jetons, fonctions activées, ACL, snapshots.
4. **Utilisateurs et groupes** : comptes locaux, correspondance OIDC, rôles.
5. **Fonctions** : catalogue, niveaux de risque, fonctions personnalisées.
6. **Journal d'audit** : qui, quoi, quand, sur quelle instance, depuis quel jeton, avec filtres et export.
7. **Réglages** : OIDC, images, quotas, expiration par défaut, exposition.

### Terminal, enregistrement et supervision (mode bastion)

Chaque instance a une **console web** (xterm.js) qui ouvre un vrai terminal dans le conteneur, et **toute session est enregistrée**.

- **Terminal** : WebSocket (RFC 6455) écrit sur la bibliothèque standard, relié à un `docker exec` avec TTY par l'API Docker. Redimensionnement, couleurs, copier-coller, plusieurs onglets par instance.
- **Sessions persistantes** : la session (le `docker exec` et son enregistrement) ne dépend pas de l'onglet. Quitter la console ou fermer le navigateur la détache ; on s'y rattache depuis la section Sessions, avec la sortie récente (64 Ko) rejouée. Un seul onglet a la main (saisie, taille) ; un autre onglet qui se rattache la prend, le précédent passe en lecture seule et peut la reprendre. Rattachement réservé au propriétaire et aux administrateurs ; ouverture, rattachement, détachement, prise de main et fermeture (avec motif) sont journalisés. Fermeture : fin du processus, bouton Terminer, `CONSOLE_DETACHED_TIMEOUT` sans onglet (1 h) ou `CONSOLE_IDLE_TIMEOUT` sans saisie (4 h). Un redémarrage du serveur ferme les sessions.
- **Enregistrement** : format asciicast v2 (`.cast`, le format d'asciinema) dans `data/recordings/<instance>/<date>-<id>.cast`, fichiers 0600, avec métadonnées (utilisateur, instance, origine, début, fin, code de sortie). Seule la sortie est enregistrée par défaut ; l'enregistrement de la saisie est une option, car il capte les mots de passe tapés.
- **Origines unifiées** : sessions ouvertes par un humain dans l'UI, et sessions de Claude par MCP. Chaque appel `exec` ou `shell` apparaît dans le même journal, avec le jeton ou le connecteur d'origine.
- **Lecteur intégré** : rejouer une session avec vitesse, pause et recherche dans le texte.
- **Supervision en direct** : voir en lecture seule une session en cours (celle d'un collègue ou de Claude), la **terminer** d'un clic, et, option, la **reprendre la main** dans le même terminal.
- **Fonction `shell`** : un shell persistant par instance que Claude pilote par MCP (variables, répertoire courant, processus longs conservés entre deux appels) pendant que tu le regardes en direct dans la console. C'est la différence avec un `exec` isolé.
- **Droits** : l'enregistrement et la supervision sont réservés à un rôle `auditor` (ou admin) ; un opérateur ne voit que ses propres sessions. Rétention configurable (jours, taille maximale par instance), purge automatique, export, empreinte de chaque fichier chaînée dans le journal pour détecter une altération.
- **Avertissement** : un enregistrement peut contenir des secrets affichés à l'écran. D'où les droits stricts, la rétention courte par défaut et la possibilité de désactiver l'enregistrement par instance.

## 8. Sécurité

Le point le plus sensible : piloter Docker, c'est un accès quasi root à l'hôte.

- Le plan de contrôle ne monte pas `/var/run/docker.sock` brut : il passe par un **socket proxy**. Limite constatée au M1 : docker-socket-proxy filtre par route et par méthode, pas par contenu, donc un serveur compromis pourrait encore demander un conteneur privilégié. Contre-mesure retenue : **démon Docker rootless dédié aux instances**, le proxy pointant dessus (une évasion ne donne alors pas root sur l'hôte). Option complémentaire : plugin d'autorisation Docker qui refuse `Privileged`, montages hôte et réseau hôte.
- Instances : pas de `--privileged`, capabilities réduites, `no-new-privileges`, profil seccomp par défaut, utilisateur non-root, limites CPU, mémoire et PIDs. Runtime renforcé (sysbox, gVisor ou rootless) en option si l'hôte le permet.
- Réseau : réseaux Docker séparés, règles de sortie, aucun accès au LAN par défaut.
- Aucun secret en clair : jetons hachés, secret OIDC et clé de session en 0600, aucun secret dans les images, les logs ou le dépôt.
- Journal d'audit en ajout seul, chaque appel MCP est enregistré (paramètres tronqués, sortie non conservée par défaut).
- Exposition : les connecteurs claude.ai appellent le serveur **depuis l'infrastructure d'Anthropic** (plage `160.79.104.0/21`, constat d'excalicloud). Donc `/mcp`, `/.well-known/oauth-*` et `/oauth/*` doivent être joignables depuis Internet, en HTTPS derrière Traefik, et exclus d'un éventuel SSO du proxy ; `/oauth/authorize` reste protégé par la session. Un tunnel privé ne suffit pas pour le cloud. Le reste de l'UI peut rester limité au réseau interne, et on peut restreindre `/mcp` à cette plage d'IP. `OAUTH_REDIRECT_HOSTS` limite les retours OAuth (défaut `claude.ai,claude.com`).
- Le conteneur du plan de contrôle lui-même suit le modèle upandown : image distroless non-root, `read_only`, `cap_drop: [ALL]`, `no-new-privileges`.
- Compromis à garder en tête : un connecteur OAuth autorisé donne à Claude les droits de l'utilisateur qui l'a validé, donc `exec` sur ses instances. D'où les ACL, les fonctions par instance et l'audit.

## 9. Déploiement et conventions

- Image unique, `compose.yaml` avec réseau externe `traefik-net`, ports commentés, `./data:/data`, labels Traefik, surcouche `docker-compose.local.yml` activée par `COMPOSE_FILE` dans `.env` pour Jarvis (port 8091, écoute sur toutes les interfaces).
- `.env.example` sans aucun secret, aucun hôte ni chemin propre au réseau de Cédric en dur : le dépôt doit pouvoir être publié tel quel.
- CI Gitea Actions : tests, build multi-étapes, push de l'image dans le registre.
- Aucun tiret cadratin dans les textes (virgules ou tirets simples).
- Git et serveurs de test passent par le terminal de Cédric (la sandbox refuse `.git` et les ports).

## 10. Jalons

| # | Contenu | Validé quand |
|---|---|---|
| M1 | Noyau : une instance, `exec` et fichiers par MCP, jeton, audit fichier | une session Claude exécute une commande dans l'instance |
| M2 | UI, authentification locale, jetons, console web et enregistrement des sessions | création d'un jeton, appel MCP, session rejouée depuis l'UI |
| M3 | Multi-instances, choix Ubuntu ou Debian, cycle de vie, snapshots | deux instances isolées de distros différentes |
| M4 | OIDC, rôles, groupes, ACL par instance, fonctions activables | un utilisateur OIDC voit seulement ses instances |
| M5 | Fonctions personnalisées, journal d'audit complet dans l'UI, expiration | outil sur mesure appelé par un agent |
| M6 | Passerelle SSH, publication Gitea, README, CI, licence | dépôt propre et image publiée |

## 11. Décisions proposées (à valider ou changer)

1. **Langage** : Go sur la bibliothèque standard uniquement. Le MCP est écrit à la main (JSON-RPC 2.0, Streamable HTTP en réponses JSON) comme `internal/mcp` d'excalicloud, et l'API Docker est appelée en HTTP sur le socket (sans SDK Docker). Aucune dépendance, comme upandown.
2. **Exécution dans l'instance** : un agent léger dans chaque conteneur (binaire Go) joint par le plan de contrôle, plutôt que `docker exec` partout, pour pouvoir limiter les sorties et streamer.
3. **Fournisseur de conteneurs** : Docker au départ, interface abstraite pour ajouter Podman ou Incus plus tard.
4. **Premier utilisateur** : compte local administrateur, OIDC activé ensuite dans Réglages.
5. **Exposition cloud** : Traefik avec TLS et URL publique, `/mcp` et OAuth joignables depuis Internet (voir section 8). Un tunnel qui publie ces routes marche aussi.
6. **Nom** : laBoxPilot (décidé le 2026-12-08, voir la vérification de disponibilité : aucun dépôt, compte, paquet npm, PyPI ou image Docker du même nom ; marques non vérifiées). Le raccourci `labox` est pris.
7. **Fournisseurs d'instances** : interface abstraite, choix par instance.
   - **M1 à M3 : Docker durci** (défaut). Sysbox en option pour Docker ou systemd à l'intérieur, ce qui évite la fonction `docker` (socket monté).
   - **M3 : fournisseur « VM »** pour une isolation matérielle (noyau propre, Docker natif dedans). Candidat recommandé : **Incus** (conteneurs système et VM, images Ubuntu et Debian, snapshots, clones, API HTTP sur socket). Alternatives : Kata Containers (garde l'API Docker), Firecracker brut (le plus léger, le plus de travail : noyau, rootfs, réseau tap, agent vsock), microsandbox.
   - Prérequis du fournisseur VM : `/dev/kvm` sur la VM hôte, donc virtualisation imbriquée activée côté Proxmox (CPU `host`). Si indisponible, on reste sur Docker durci avec Sysbox.
8. **WebSocket** : écrit à la main sur la bibliothèque standard (environ 200 lignes), pour garder zéro dépendance.

## 12. Code repris des projets existants

| Besoin | Source | À adapter |
|---|---|---|
| Comptes locaux, sessions, limiteur, OIDC, groupes, administrateurs | `upandown/internal/auth` (accounts, session, oidc, jwt) | rôles et groupes vers ACL d'instances |
| Jetons d'API hachés | `upandown/internal/tokens` ou `excalicloud-dev/internal/tokens/tokens.go` | portée par instance, expiration |
| OAuth 2.1 pour connecteurs claude.ai | `excalicloud-dev/internal/tokens/oauth.go`, `http.go` | consentement par instance |
| Serveur MCP (JSON-RPC, outils, 401 avec `resource_metadata`) | `excalicloud-dev/internal/mcp/mcp.go`, `tools.go` | outils `exec`, fichiers, services |
| Page « Accès API et MCP » (adresse, jetons, connecteurs) | `excalicloud-dev/frontend/src/ApiAccess.tsx` | ajouter la portée |
| Administration (utilisateurs, inscription, quotas) | `upandown/internal/api/admin.go`, `SettingsDialog.tsx` | quotas d'instances et de ressources |
| Charte, icônes, dialogues, bandeau de gauche, schéma dynamique | `upandown/frontend/src/styles.css`, `papicons.ts`, `Dialogs.tsx`; `talosbuilder/frontend/src/Diagram.tsx` | écrans propres à laboxpilot |
| Image distroless non-root, compose Traefik, `read_only`, healthcheck | `upandown/Dockerfile`, `docker-compose.yml` | ajout du socket proxy |
| Notices tierces, licence MIT | `THIRD_PARTY_NOTICES.md`, `LICENSE` | |

Reste à écrire : le pilotage Docker (créer et superviser les instances), l'agent dans le conteneur, le registre de fonctions avec ACL, le journal d'audit, les écrans instances.

## 13. Questions ouvertes

Réponses de Cédric (2026-12-08) :

- **Hébergement** : tout en un sur la VM (Docker, socket proxy, plan de contrôle et instances sur la même machine). Valide.
- **Exposition** : la VM est joignable depuis Internet en HTTPS, donc connecteur OAuth claude.ai possible.
- **OIDC** : comme logstream (même fournisseur, mêmes claims de groupes).
- **Terminal** : oui, console web avec enregistrement des sessions, façon bastion (section 7).

Encore ouvert :

- **Runtime** : Docker durci au départ (M1 à M3). Pour la suite, Sysbox ou fournisseur VM (Incus recommandé) : dépend de la présence de `/dev/kvm` sur la VM hôte (`ls /dev/kvm`, CPU `host` et virtualisation imbriquée dans Proxmox) et de l'acceptation d'installer un paquet de plus.
- **Licence** : **Apache 2.0, validée par Cédric le 2026-12-08**, compatible avec les dépendances embarquées (React, Vite, xterm.js en MIT). Fichiers `LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES.md` pour les parties reprises d'upandown et excalicloud (MIT, code de Cédric donc relicenciable).
- **Base de code** : **upandown** (structure, authentification, jetons, administration, charte, Dockerfile, compose), décidé par Cédric le 2026-12-08. Upandown n'a ni MCP ni OAuth : ces deux morceaux sont repris d'excalicloud (`internal/mcp`, `internal/tokens/oauth.go`).
