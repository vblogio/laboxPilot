# laBoxPilot : guide des fonctions

Référence détaillée, fonction par fonction. Présentation générale : [README](../README.md). Questions courantes : [FAQ](faq.md).

## Sommaire

1. [Droits](#droits)
2. [Instances et interface](#instances-et-interface)
3. [Accès root](#acces-root)
4. [systemctl et services](#systemctl-et-services)
5. [Routage IP (Forward)](#routage-ip-forward)
6. [Réseaux façon NSX](#reseaux-facon-nsx)
7. [Accès Internet](#acces-internet)
8. [Ports publiés et adresses d'exposition](#ports-publies-et-adresses-dexposition)
9. [Volume /work](#volume-work)
10. [Volumes supplémentaires](#volumes-supplementaires)
11. [Snapshots](#snapshots)
12. [Time navigator](#time-navigator)
13. [Vue Topologie et export Excalidraw](#vue-topologie-et-export-excalidraw)
14. [Console web et sessions](#console-web-et-sessions)
15. [Journal et pastille d'activité](#journal-et-pastille-dactivite)
16. [Accès MCP et jetons](#acces-mcp-et-jetons)
17. [Paramètres](#parametres)
18. [Maintenance (orphelins)](#maintenance-orphelins)
19. [Authentification et OIDC](#authentification-et-oidc)
20. [Sécurité](#securite)
21. [Limites connues et durcissement](#limites-connues-et-durcissement)

<a id="droits"></a>

## Droits

Un administrateur voit et gère tout. Un utilisateur gère les instances qu'il a créées et les jetons qu'il a émis, limités à ses instances (la portée « toutes » est réservée aux administrateurs). Une instance créée en CLI n'a pas de propriétaire : seuls les administrateurs la voient. Un jeton MCP ne peut ni gérer les jetons ni les comptes. Les actions de l'interface (préfixe `ui:`) sont dans le même journal d'audit chaîné que les appels MCP.

<a id="instances-et-interface"></a>

## Instances et interface

Une instance est un conteneur Docker durci (Debian 13 ou Ubuntu 24.04) avec son réseau propre, son volume `/work` et sa configuration. La vue **Instances** présente une carte par instance :

- ligne 1, les fenêtres : **Configuration** (modale à onglets : Général, Ressources, Volumes, Ports, Réseaux, Snapshots, Accès root, Routage IP), **Compose** (fichiers compose et Dockerfile équivalents), **Assistant** (connexion d'un client MCP) ;
- les jauges RAM / vCPU ;
- les interrupteurs d'administration : **Root**, **systemctl**, **Forward**, **Internet** ;
- ligne 2 : **Console**, **Console root**, bouton marche/arrêt (vert = démarrée, confirmation avant arrêt) et corbeille.

La description d'une instance se modifie dans l'onglet Général, sans recréation du conteneur.

<a id="menu-lateral-et-a-propos"></a>

**Menu latéral et À propos.** Le menu donne les vues de travail, chacune avec son icône : Instances, Topologie, Time navigator, Sessions, Journal. Une punaise, en bas du menu, l'**épingle** (colonne fixe, par défaut) ou le **désépingle** : il se réduit alors à une colonne d'icônes et se déplie par-dessus le contenu au survol. La même punaise sert au panneau Réseaux de la vue Topologie (droite = épinglé, inclinée = désépinglé). Le bouton de la barre du haut masque toujours le menu entier (tiroir sous 860 px). En bas du menu, **À propos** ouvre une fenêtre avec la version de laBoxPilot, sa révision et sa date de construction, la version de Go, le mode d'authentification, le point d'entrée et les versions du protocole MCP, le systemctl de remplacement, et pour l'hôte Docker : version du moteur, système, noyau, vCPU, mémoire et pilote de stockage (`GET /api/about`, tout utilisateur connecté). « Copier les informations » les met dans le presse-papiers (utile pour un rapport d'incident). La version vient du build : `LABOXPILOT_VERSION`, `LABOXPILOT_COMMIT` et `BUILD_DATE` du `.env`, passés en arguments par `docker compose build` (`-ldflags -X main.version=…`) ; sans eux, la version du code (celle du tableau « Versions » du README) et la date du build. « dev » n'apparaît que pour un binaire construit hors Docker avec une version vide.

- **Configuration d'instance** (interface, bouton « Configuration » ou roue dentée de la carte) : fenêtre modale à onglets, sur le modèle des Paramètres d'upandown / Excalicloud : Général, Ressources, Volume /work, Ports, Réseaux, Snapshots, Accès root et Routage IP (administrateurs). Chaque onglet applique ses changements ; la fenêtre reste ouverte et se met à jour.
- **docker-compose équivalent** (interface, bouton « Compose » de la carte) : fenêtre qui donne le fichier `docker compose` équivalent de l'instance (image, limites, `cap_drop`/`cap_add`, `security_opt`, utilisateur, volume, réseaux, ports), avec « Copier ». Il est généré côté serveur à partir de la même description que le conteneur réellement créé. Lecture seule : laBoxPilot n'utilise pas compose pour créer les instances.
- **Dockerfile équivalent** (onglet « Dockerfile » de la même fenêtre, `GET /api/instances/<nom>/dockerfile`, propriétaire ou administrateur) : brouillon de Dockerfile **autonome** (sans contexte : `docker build -t mon-image - < Dockerfile`) pour reconstruire à la main une image proche de l'instance, avec « Actualiser », « Copier » et « Télécharger ». Il part de l'image amont de la distribution (`debian:trixie-slim`, `ubuntu:24.04`, sinon `<ID>:<VERSION_ID>` de `/etc/os-release`, signalée « à vérifier ») et reprend l'image laBoxPilot : paquets du label `laboxpilot.packages`, systemctl de remplacement (version figée, sha256 vérifié) et `lbp-boot` en ligne (heredoc), utilisateur `agent` (uid 1000) et `/work`, labels, `EXPOSE` des ports publiés, `USER root` + `CMD lbp-boot` si systemctl est actif (sinon `agent` + `sleep infinity`). Si l'instance tourne, le conteneur est inspecté **en agent, sans rien modifier** :
  - paquets ajoutés : `apt-mark showmanual` moins le label, limités aux paquets demandés dans `/var/log/apt/history.log` (les commandes apt de l'instance sont rappelées en commentaire, avec les versions observées) ; sans historique, les paquets `required`/`important` et les bibliothèques sont écartés. Debian et Ubuntu seulement ;
  - comptes créés (uid 1000 à 59999 hors `agent`) → `useradd` ;
  - services activés (`/etc/systemd/system/*.wants`) venant des paquets ajoutés → `systemctl enable` ; unit files écrits à la main → en commentaire, à activer après leur `COPY` ; ceux de l'image d'origine (`apt-daily.timer`...) sont écartés ;
  - fichiers modifiés (`docker diff` sous `/etc`, `/opt`, `/usr/local`, `/srv`), **en commentaires** : fichiers hors paquet, fichiers de configuration de paquet modifiés (md5 de dpkg), liens symboliques, suppressions ; un dossier de plus de 10 fichiers est résumé en une ligne. Les fichiers de paquets intacts, caches et sauvegardes de comptes sont ignorés. Pour activer les `COPY`, récupérer les fichiers (`docker cp laboxpilot-<nom>:<chemin> .`) dans un contexte de build.

  Instance arrêtée : configuration seule, signalée en tête de l'onglet. Ressources, capacités, réseaux, volumes et ports publiés restent dans le compose.
- **Ressources par instance** : mémoire, vCPU et processus modifiables à chaud dans l'onglet « Ressources » (`PUT /api/instances/<nom>/resources`, `docker update` : ni recréation ni redémarrage ; propriétaire ou administrateur ; audit `ui:instance.resources`). Docker refuse une mémoire inférieure à la consommation en cours. La limite mémoire + swap suit (double de la mémoire, comme `docker run --memory`). Le compose équivalent les montre en `deploy.resources.limits` (`memory`, `cpus`, `pids`) et `memswap_limit`.
- **Maximums par instance** (Paramètres › Général, administrateurs) : par défaut d'après l'hôte Docker (`GET /info`) : RAM physique moins 10 %, tous les vCPU ; ou `INSTANCE_MAX_MEMORY_MB` (Mo) et `INSTANCE_MAX_CPUS` du `.env`, qui remplacent ce calcul ; réglables dans l'interface sans dépasser le physique (`PUT /api/admin/limits`, 0 = revenir au défaut, `DATA_DIR/resource-limits.json`, audit `ui:settings.limits`). Précédence : interface > `.env` > automatique, toujours plafonnée au physique. Ils bornent création, restauration et modification à chaud ; les instances existantes au-delà ne sont pas touchées. Hôte injoignable : bornes fixes (256 Go, 128 vCPU).
- **Jauges RAM / vCPU** (interface, cartes des Instances) : la barre représente l'allocation de l'instance, le remplissage l'usage réel mesuré par Docker (`GET /containers/{id}/stats`, toutes les 5 s tant que la vue est affichée, instances démarrées seulement ; mémoire hors cache inactif, comme `docker stats`), le trait « min » le minimum autorisé (256 Mo, 0,1 vCPU). Ambre au-delà de 80 %, rouge au-delà de 95 %. Info-bulle : allocation en multiple du minimum et part de l'hôte, lue par `GET /info` (`INFO: 1` sur docker-socket-proxy, lecture seule ; sans elle, la part de l'hôte n'est pas affichée).

<a id="acces-root"></a>

## Accès root

Désactivé par défaut, autorisé par un **administrateur** (case « Accès root » de « Nouvelle instance », bouton « Autoriser root / Retirer root » sur la carte, ou `instance root <nom>`). Il sert à installer des paquets (`apt-get install ...`).

- **Comment** : la commande est lancée en root par `docker exec -u root` (console « Console root », ou `exec` avec `as_root: true`). Pas de `sudo` dans les images : `no-new-privileges` l'empêcherait de toute façon et reste actif.
- **Capacités** : le conteneur reçoit `CHOWN DAC_OVERRIDE FOWNER FSETID SETUID SETGID SETFCAP KILL AUDIT_WRITE` (le minimum pour apt/dpkg) et `SYS_CHROOT` (séparation de privilèges de sshd), toutes dans le jeu par défaut de Docker. L'utilisateur `agent` n'en hérite pas ; seuls les processus root (commandes root, services) les utilisent. Toujours pas de `--privileged`, ni `SYS_ADMIN`, ni `NET_ADMIN` (sauf routage IP autorisé, voir [Routage IP](#routage-ip-forward)).
- **Recréation** : Docker ne modifie pas les capacités d'un conteneur existant. Autoriser root sur une instance créée sans le recrée, à partir d'un snapshot automatique de son état : `/work`, paquets et `/home/agent` sont conservés (voir [Snapshots](#snapshots)). Retirer root ne recrée rien (les paquets restent, les commandes root sont refusées).
- **Réseau** : apt a besoin de l'accès Internet de l'instance (interrupteur de sa carte ou vue Topologie ; interdit par défaut, voir [Accès Internet](#acces-internet)). Si l'hôte filtre la sortie des instances, autoriser au moins les miroirs Debian/Ubuntu (HTTP 80/HTTPS 443) et le DNS.
- **Paquets** : ce qui est installé hors de `/work` vit dans la couche inscriptible du conteneur. Il survit aux recréations (snapshot automatique) mais disparaît avec l'instance, sauf snapshot gardé. Pour un outil commun à toutes les instances, l'ajouter à l'image (`EXTRA_PACKAGES`).
- **Paquets de base** : la liste est dans l'argument `BASE_PACKAGES` du Dockerfile de l'image ; elle est recopiée, avec `EXTRA_PACKAGES`, dans le label `laboxpilot.packages`, et la version du systemctl dans `laboxpilot.systemctl`. L'onglet Général de la configuration d'instance les affiche (lus sur le conteneur, donc ceux de l'image qui l'a créé). Une image personnalisée (`IMAGE_DEBIAN`/`IMAGE_UBUNTU`) peut poser ces labels elle aussi.
- **Audit** : `ui:instance.root` (activation, recréation), `ui:console.open` avec `user: root`, `exec` avec `as_root: true`.

<a id="systemctl-et-services"></a>

## systemctl et services

Pas de systemd dans les instances : un systemctl de remplacement et un petit processus de démarrage (`lbp-boot`) le remplacent.

- **Services (systemctl)** : pas de systemd dans les instances. Les images embarquent à la place [docker-systemctl-replacement](https://github.com/gdraheim/docker-systemctl-replacement) en `/usr/bin/systemctl` (script Python, version figée et vérifiée par SHA-256), qui lit les unit files livrés par les paquets : `systemctl start|stop|restart|status|enable|disable <service>` marche en root pour ssh, nginx, postgresql, redis… sans connaître la commande du démon. `apt install` active (`enable`) les services du paquet comme sur une Debian classique, sans les démarrer : `systemctl start <service>` la première fois.
- **Relance au démarrage** : avec l'accès root, le processus principal du conteneur est `lbp-boot` en root (sous l'init `tini`, qui récupère les zombies) au lieu de `sleep infinity` en agent. Il lance `systemctl default` (services activés), puis attend ; à l'arrêt du conteneur, `systemctl halt` arrête proprement les services. Aucun processus Python ne reste en mémoire. Les services activés repartent donc après un redémarrage de l'hôte, une recréation (s'ils sont dans l'image) ou la restauration d'un `docker commit`. Un conteneur root créé avant cette fonction garde `sleep infinity` : le recréer (changement de ports, par exemple) ; l'onglet Général de la configuration le signale. Retirer root ne recrée rien : les services activés continuent de repartir.
- **systemctl (interrupteur « systemctl » de la carte, administrateurs ; bouton ⓘ pour l'explication)** : services activés (`systemctl enable`) démarrés avec le conteneur par `lbp-boot`, en root, et arrêtés proprement avec lui. Actif par défaut avec les capacités root. Coupé, le conteneur tourne en `sleep infinity` en agent (systemctl reste utilisable à la main en root). L'activation donne les capacités root sans autoriser les commandes root. Si le conteneur n'a pas le systemctl de remplacement (image antérieure ou autre), laBoxPilot l'installe d'abord selon `/etc/os-release` : python3 par le gestionnaire de paquets (apt, dnf/yum, zypper, pacman ; accès Internet de l'instance requis), `dpkg-divert` (Debian/Ubuntu) ou mise de côté du vrai systemctl, systemctl3.py récupéré par le serveur au démarrage de laBoxPilot, vérifié par sha256 et gardé en cache (`DATA_DIR/boot`), puis copié dans le conteneur (rien n'est téléchargé depuis l'instance pour lui) ; état du cache, empreinte et dernière version publiée dans Paramètres › Général (« Vérifier maintenant »), `lbp-boot`. Les commandes exactes et l'équivalent Dockerfile sont affichés avant confirmation (`GET /api/instances/{name}/services/plan`, conteneur démarré). Distributions : Debian, Ubuntu, Fedora/RHEL et dérivées, openSUSE, Arch ; Alpine refusée (OpenRC, paquets sans unit files). Recréation du conteneur (snapshot automatique), deux fois si les capacités root manquaient ; le dernier snapshot porte le label `laboxpilot.systemctl`. Audit `ui:instance.services`.

<a id="routage-ip-forward"></a>

## Routage IP (Forward)

Interdit par défaut, autorisé par un **administrateur** (interrupteur « Forward » de la carte, sous « Root »). Il prépare une instance à servir de routeur, de pare-feu ou de passerelle (edge) pour d'autres instances. Un reverse proxy (Traefik, nginx) n'en a pas besoin : il ne fait que relayer des connexions.

- **Effet** : `net.ipv4.ip_forward=1` (sysctl de l'espace réseau du conteneur, pas de l'hôte) et capacités `NET_ADMIN NET_RAW` (routes, iptables/nftables). Comme les capacités root, elles ne servent qu'aux commandes root (console root, `exec` avec `as_root`) ; l'utilisateur `agent` n'en hérite pas. Configurer iptables demande donc aussi l'accès root.
- **Recréation** : Docker ne modifie ni les sysctls ni les capacités d'un conteneur existant : autoriser comme retirer recrée le conteneur à partir d'un snapshot automatique (`/work`, paquets et `/home/agent` conservés), redémarré s'il tournait.
- **Limite** : les autres instances gardent la passerelle Docker de leur réseau comme route par défaut ; les faire sortir par l'instance routeur est à faire à part.
- **Audit** : `ui:instance.forward` (activation, recréation).

<a id="reseaux-facon-nsx"></a>

## Réseaux façon NSX

Deux sortes de réseaux, tous des bridges Docker gérés par laBoxPilot (label `laboxpilot.managed=true`) :

- **Réseau propre** `laboxpilot-<nom>` : créé avec l'instance, **réservé à elle**. C'est le seul qui puisse ouvrir l'accès Internet de l'instance (voir [Accès Internet](#acces-internet)).
- **Réseau partagé** `lbpnet-<nom>` : objet créé explicitement dans la vue Topologie (panneau « Réseaux », bouton « + Nouveau » : nom, sous-réseau IPv4 facultatif de /16 à /29, passerelle = première adresse), **toujours interne** : il ne sert qu'aux échanges entre instances (est-ouest). `POST /api/networks` (`{"name": "back", "subnet": "10.20.0.0/24"}`), `DELETE /api/networks/<réseau>`.

L'onglet « Réseaux » de la configuration d'une instance la branche **en plus** sur des réseaux partagés. `GET /api/networks`, `PUT /api/instances/<nom>/networks`.

- **À chaud** : `docker network connect` / `disconnect`, sans recréer le conteneur. Les réseaux sont enregistrés et rebranchés quand le conteneur est recréé (ports, accès root).
- **Réseau propre d'une autre instance** : on ne peut pas y brancher une instance. Les rattachements de ce type faits avant ce modèle restent actifs mais sont signalés (« hérité », dans la vue Topologie et l'onglet Réseaux) : pour les remplacer, brancher les instances sur un réseau partagé puis décocher l'ancien rattachement.
- **Droits** : tout utilisateur crée ses réseaux partagés et y branche ses instances ; il ne voit ni n'utilise ceux des autres comptes. Un administrateur voit et utilise tous les réseaux partagés. Aucun réseau hors laBoxPilot (`bridge`, `host`, réseau Traefik...).
- **Suppression** : un réseau partagé se supprime quand plus aucune instance n'y est branchée (par son créateur ou un administrateur). Supprimer une instance détache d'abord de son réseau propre les instances qui y étaient reliées (rattachements hérités).
- **Résolution** : sur un même réseau, les instances se joignent par le nom de leur conteneur (`laboxpilot-<nom>`).
- **Limites** : 8 réseaux supplémentaires par instance. **Audit** : `ui:instance.networks`, `ui:network.create`, `ui:network.delete`.

<a id="acces-internet"></a>

## Accès Internet

Tout réseau créé par laBoxPilot l'est en `internal` : ni passerelle par défaut ni NAT, donc aucune sortie vers Internet (ni vers le LAN). Un administrateur ouvre ou coupe l'accès Internet d'une instance par l'interrupteur « Internet » de sa carte, ou celui de son réseau propre dans la vue Topologie (`PUT /api/networks/laboxpilot-<nom>/internet`, `{"allowed": true}`).

- **Seul le réseau propre peut être ouvert** : un réseau partagé reste interne (la demande est refusée). Un réseau partagé ou personnalisé déjà autorisé (créé avant ce modèle) est signalé « ⚠ Internet » et son interrupteur ne sert plus qu'à le couper.
- **Ports publiés** : Docker ne publie pas de port sur un réseau `internal`. Les ports d'une instance dont le réseau propre est interdit sont inopérants (pastilles barrées dans la vue Topologie) ; ils reviennent dès qu'il est autorisé.
- **Bascule** : Docker ne modifie pas l'option `internal` d'un réseau existant. laBoxPilot détache ses conteneurs (instances arrêtées comprises), recrée le réseau avec les mêmes labels et la même plage d'adresses, puis les rattache à chaud dans l'ordre de leurs adresses (l'IPAM de Docker les attribuant dans l'ordre, chacun retrouve en général la sienne ; pas d'adresse fixe, que Docker ne réserve pas pour un conteneur arrêté). Les connexions ouvertes sur ce réseau sont coupées ; en cas d'échec, le réseau d'origine est remis.
- **Réseaux existants** : ceux créés avant cette fonction gardent leur état (en général autorisé) ; l'interrupteur affiche l'état réel lu dans Docker.
- **Audit** : `ui:instance.internet` (réseau, état demandé).

<a id="ports-publies-et-adresses-dexposition"></a>

## Ports publiés et adresses d'exposition

Réservé aux **administrateurs** (onglet « Ports » de la configuration d'instance, `PUT /api/instances/<nom>/ports`, ou `instance ports <nom> ...`). Chaque port est l'équivalent de `docker run -p IP:HÔTE:CONTENEUR/proto`.

- **Adresse par défaut `127.0.0.1`** : le port n'est joignable que depuis l'hôte (tunnel SSH, reverse proxy local). `0.0.0.0` (ou `::`) l'ouvre sur toutes les interfaces, sans passer par le reverse proxy ni l'authentification de laBoxPilot ; la carte le signale en ambre.
- **Adresses nommées** (Paramètres › Adresses, administrateurs) : IP de l'hôte nommées (« LAN » 192.168.1.10, `DATA_DIR/host-addresses.json`), proposées avec `127.0.0.1` et `0.0.0.0` dans l'onglet Ports et la restauration dans une nouvelle instance ; le port n'écoute que sur cette interface. laBoxPilot tourne dans un conteneur et ne voit pas les interfaces de l'hôte : la détection, faite au démarrage (`HOST_ADDR_DETECT`, défaut `true`) et relançable dans l'onglet, lance un conteneur jetable en réseau `host` (image d'instance, sans capacités, nobody, lecture seule, supprimé ensuite) qui lit `/proc/net` (`fib_trie`, `route`, `if_inet6`) ; ponts Docker et veth écartés, les adresses détectées sont proposées dans les sélecteurs. API : `GET /api/host-addresses`, `PUT /api/admin/host-addresses`, `POST /api/admin/host-addresses/detect`, audit `ui:settings.host-addresses`.
- **Recréation** : Docker ne modifie pas les publications d'un conteneur existant. Changer la liste recrée le conteneur à partir d'un snapshot automatique de son état : `/work`, paquets et `/home/agent` sont conservés, les processus et les consoles ouvertes sont coupés. Une instance arrêtée reste arrêtée.
- **Conflits** : un port hôte déjà publié par une autre instance (même protocole, même adresse, ou l'une des deux en `0.0.0.0`) est refusé avant toute recréation. Un port pris hors laBoxPilot fait échouer le démarrage : l'ancien conteneur est alors remis, la liste n'est pas modifiée.
- **Limites** : 32 ports par instance, tcp ou udp, 1 à 65535.
- **Audit** : `ui:instance.ports` (liste appliquée au format `IP:HÔTE:CONTENEUR/proto`, recréation).

<a id="volume-work"></a>

## Volume /work

`/work` est le seul dossier accessible aux outils MCP ; il survit à la recréation du conteneur (accès root, ports). La carte de chaque instance indique ce qui y est monté.

- **Par défaut** : un volume Docker nommé `laboxpilot-<instance>-work`, créé pour l'instance (purgé avec `instance rm --purge`).
- **Reprise d'un volume** (administrateurs) : à la création, un volume `laboxpilot-*-work` existant et non monté (instance supprimée sans purge) peut être repris (`GET /api/volumes`, `instance create --work-volume`). Seuls ces noms sont acceptés : aucun autre volume de l'hôte ne peut être monté.
- **Dossier de l'hôte** (administrateurs, si `WORK_ROOT` est défini) : un sous-dossier de `WORK_ROOT` est monté en bind (`instance create --work-bind projets/x`). Le chemin est validé (segments simples, pas de `..`), un dossier déjà monté par une autre instance, ou imbriqué avec lui, est refusé. Le dossier doit exister et appartenir à l'uid 1000 (`sudo install -d -o 1000 -g 1000 $WORK_ROOT/projets/x`) ; il n'est jamais effacé, même avec `--purge`.
- **Audit** : `ui:instance.create` porte `work` (`volume:<nom>` ou `bind:<chemin>`).

<a id="volumes-supplementaires"></a>

## Volumes supplémentaires

En plus de `/work`, une instance peut monter jusqu'à 8 volumes (onglet **Volumes** de la configuration, `PUT /api/instances/{nom}/mounts`, `instance mounts <nom> SOURCE:CIBLE[:ro]...`). Ils servent aux commandes et aux services de l'instance ; les outils de fichiers MCP restent limités à `/work`.

- **Volume Docker nommé** : créé par Docker s'il n'existe pas. Un utilisateur ne monte que des volumes `laboxpilot-<instance>-...` non montés par une autre instance ; un administrateur peut monter tout volume existant (hors volumes de travail `laboxpilot-*-work`).
- **Dossier de l'hôte** (administrateurs seulement) : chemin complet sur l'hôte Docker, sous une des racines de `BIND_ROOTS` (séparées par `:`, défaut `WORK_ROOT` ; les deux vides : désactivé). Le dossier doit exister et appartenir à l'uid 1000 pour être modifiable par l'agent. Un utilisateur peut garder ou retirer un dossier monté par un administrateur, pas en ajouter.
- **Cible** : chemin absolu, ni `/`, ni `/work`, ni un dossier système (`/bin`, `/etc`, `/usr`, `/proc`...). Option lecture seule.
- **Recréation** : Docker ne modifie pas les montages d'un conteneur existant ; un snapshot automatique est pris, puis le conteneur est recréé (comme pour les ports).
- **Purge** : `instance rm --purge` efface les volumes `laboxpilot-<instance>-...` que plus aucune instance ne monte ; jamais un autre volume ni un dossier de l'hôte.
- **Audit** : `ui:instance.mounts`.

<a id="snapshots"></a>

## Snapshots

Onglet « Snapshots » de la configuration d'instance. Un snapshot est un `docker commit` de la couche inscriptible du conteneur (paquets installés, `/etc`, `/home/agent`...) en une image locale `laboxpilot-snap/<instance>:<AAAAMMJJ-HHMMSS>` (labels `laboxpilot.snapshot`, `laboxpilot.instance`, `laboxpilot.owner`, `laboxpilot.distro`, note facultative). Le conteneur est mis en pause le temps du commit.

- **Non compris** : `/work` (volume, déjà persistant, à sauvegarder à part) et l'état d'exécution (processus, mémoire). Les services se relancent au démarrage du conteneur.
- **Automatique** avant chaque recréation (ports, activation de root, restauration) : le nouveau conteneur part de ce snapshot, rien n'est perdu. Si le commit échoue, la recréation n'a pas lieu.
- **Restaurer** : recrée le conteneur depuis le snapshot avec la configuration actuelle de l'instance (ressources, ports, réseaux, `/work`, root), après un snapshot automatique de l'état courant. Le conteneur redémarre s'il tournait.
- **Nouvelle instance depuis un snapshot** (clonage) : bouton « Cloner » de l'onglet, ou champ « Source » de « Nouvelle instance ». La distribution est celle du snapshot ; le reste (nom, ressources, `/work`, root) se choisit comme pour une création. Les snapshots restent après la suppression d'une instance (sauf `--purge`) : c'est le moyen de la recréer.
- **Rétention** : `SNAPSHOT_MAX` (défaut 5) par instance. Au-delà, les snapshots automatiques les plus anciens non utilisés sont supprimés ; les manuels ne le sont jamais (création refusée quand la limite est atteinte sans auto supprimable). Un snapshot sur lequel tourne une instance ne peut pas être supprimé.
- **Droits** : le propriétaire de l'instance et les administrateurs. Un snapshot d'instance supprimée reste visible de son propriétaire.
- **Place et couches** : chaque snapshot ajoute une couche à l'image (une restauration ou une recréation empile sur la précédente). Taille de la couche affichée dans l'onglet. Docker limite une image à environ 125 couches.
- **Image d'origine purgée** : avec le magasin d'images containerd (Docker 29), `docker commit` échoue (« content digest ... not found ») si l'image dont est parti le conteneur a été reconstruite et son contenu purgé, ce qui arrive aux instances créées avant une reconstruction des images au déploiement. laBoxPilot se replie alors sur `docker export` / `docker import` : image à une seule couche (taille complète du système de fichiers), avec l'utilisateur, l'environnement, la commande et les labels du conteneur. Les snapshots suivants repartent en `commit` normal.
- **Proxy Docker** : `COMMIT: 1` et `IMAGES: 1` sur docker-socket-proxy. `IMAGES` ouvre aussi la construction et le téléchargement d'images au serveur laBoxPilot (même limite « par route » que ci-dessous).
- **Audit** : `ui:snapshot.create`, `ui:snapshot.restore` (avec `full`, `applied`, `skipped`, `recreatedNetworks` pour une restauration complète), `ui:snapshot.delete`, `ui:instance.create` avec `snapshot`.

<a id="time-navigator"></a>

## Time navigator

Menu latéral « Time navigator » : frise des snapshots d'une instance, du plus ancien à l'état actuel. Chaque snapshot enregistre aussi la configuration de l'instance au moment de la prise (label `laboxpilot.snapshot.config`, JSON) : ressources, outils MCP, accès root, routage IP, ports publiés, `/work`, volumes supplémentaires, réseaux partagés (nom, plage, propriétaire) et accès Internet du réseau propre. En choisissant un point, la vue compare élément par élément le snapshot et l'état actuel, puis « Restaurer ce point » recrée le conteneur depuis le snapshot avec cette configuration (`POST /api/instances/<nom>/restore` avec `full: true` ; plan : `GET /api/instances/<nom>/restore-plan?ref=`). L'état courant est d'abord figé dans un snapshot automatique, qui porte lui-même sa configuration : la restauration se défait depuis la même frise.

- **Réseaux** : adresses IP non fixes (le nom DNS du conteneur reste valable). Un réseau partagé supprimé depuis est recréé à l'identique (internal, même plage, même propriétaire) si la case est cochée, sinon l'instance est restaurée sans lui ; recréation réservée à son propriétaire et aux administrateurs. Un rattachement hérité au réseau propre d'une autre instance n'est pas restauré. L'accès Internet du réseau propre est remis à l'état du snapshot (réseau recréé à chaud, comme l'interrupteur).
- **Blocages** : port hôte publié depuis par une autre instance, `/work` monté ailleurs, dossier hors `BIND_ROOTS` : restauration refusée, la ligne est signalée. Un volume Docker supprimé depuis est recréé vide (signalé).
- **Droits** : les changements réservés aux administrateurs (root, routage IP, ports, `/work`, accès Internet, dossiers de l'hôte) sont refusés à un utilisateur ; les autres éléments et le système de fichiers restent restaurables par le propriétaire.
- **Ressources** : reprises du snapshot par défaut ; case décochée (`keepResources: true`), mémoire, vCPU et processus actuels gardés. Des valeurs au-delà des maximums en vigueur sont signalées et décochées d'office.
- **Snapshots antérieurs** (sans configuration) : marqués « fichiers seulement » ; restaurés comme avant, avec la configuration actuelle.
- **Restaurer dans une nouvelle instance** : depuis un point de la frise, crée une autre instance (nom et description proposés) à partir du snapshot, l'instance d'origine n'étant pas touchée. Repris au choix : root, routage IP, ports, réseaux partagés, accès Internet, volumes supplémentaires (décochés : ils seraient partagés avec l'instance d'origine). `/work` est un nouveau volume ; mémoire, vCPU et processus proposés depuis le snapshot et modifiables ; un port hôte déjà publié n'est pas repris ; un réseau partagé supprimé ou non utilisable non plus. `POST /api/instances` accepte pour cela `forward`, `ports`, `mounts`, `networks`, `internet` (administrateurs, sauf réseaux partagés utilisables par l'appelant).

<a id="vue-topologie-et-export-excalidraw"></a>
<a id="vue-infra-et-export-excalidraw"></a>

## Vue Topologie et export Excalidraw

Menu **Topologie** (anciennement « Infra » ; l'ancienne adresse `/infra` redirige vers `/topologie`) : schéma SVG, dessiné dans le navigateur (aucune bibliothèque externe), de l'hôte Docker (vCPU et mémoire), de laBoxPilot (point d'entrée MCP, `docker exec` via le socket-proxy) et, pour chaque instance visible, son réseau bridge (accès Internet autorisé ou interdit), son conteneur (état, jauges RAM / vCPU, accès root), ses ports publiés (adresse d'écoute → port du conteneur ; en orange : toutes les interfaces), son volume de travail `/work` (volume nommé, volume repris ou dossier de l'hôte), ses volumes supplémentaires et le nombre de ses snapshots (ligne « N snapshots · dernier » au bas du conteneur, sans copies empilées). Le survol donne le détail.

- **Conventions** : les connexions réseau (MCP, `docker exec`, ports publiés, interfaces, sortie NAT) se terminent par un point de jonction ; seules les liaisons de volumes portent une flèche. La sortie Internet descend le long du bord droit et seuls les réseaux autorisés y sont reliés (NAT) ; chaque barre de réseau indique « Internet » ou « interne ». Dans le panneau Réseaux, un interrupteur par réseau (administrateurs).
- **Réseaux** : une zone unique sous les conteneurs ; le réseau propre d'une instance est un segment court, un réseau partagé une barre sur toute la largeur, chaque réseau garde sa couleur. Le panneau « Réseaux », à droite du schéma, crée et supprime les réseaux partagés et porte l'interrupteur d'accès Internet de chaque réseau propre. Il est **épinglable** avec la même punaise que le menu latéral : épinglé, il occupe une colonne ; désépinglé, il se réduit à un onglet vertical « Réseaux » et s'ouvre par-dessus le schéma au survol ou au clic (sous 1150 px de large : masqué, bouton « Réseaux » pour le rappeler). État mémorisé dans le navigateur.
- **En direct** : le flux du journal (`/api/audit/stream`) redessine le schéma après chaque action sur une instance (création, ports, arrêt...) et fait clignoter le lien `docker exec` à chaque appel MCP ; états et mesures sont relus toutes les 5 à 8 s.
- **Export Excalidraw** : un bouton télécharge le schéma en fichier `.excalidraw` (`laboxpilot-topologie-<date>[-main-levee].excalidraw`), en style classique ou main levée, à ouvrir dans Excalidraw ou Excalicloud. Le fichier demande une ouverture à 120 % (`appState.zoom`), vue calée en haut à gauche ; un éditeur qui recadre le schéma à l'ouverture peut l'ignorer.
- Lisible en thème clair et sombre ; les instances passent sur plusieurs rangées selon la largeur.

<a id="console-web-et-sessions"></a>

## Console web et sessions

Boutons **Console** (shell `agent` dans `/work`) et **Console root** (si l'accès root est autorisé) de la carte : terminal xterm.js dans le navigateur, par `docker exec`.

- **Enregistrement** : chaque session est enregistrée (asciicast v2, empreinte SHA-256), sortie seule par défaut (`CONSOLE_RECORD_INPUT=true` pour la saisie, déconseillé : mots de passe compris). Menu **Sessions** : rejeu avec pause, vitesse et barre de position.
- **Sessions persistantes** : fermer l'onglet détache la console sans la tuer ; on s'y rattache depuis Sessions. Un seul onglet a la main à la fois. Fermeture automatique après `CONSOLE_DETACHED_TIMEOUT` sans onglet (défaut 1 h) ou `CONSOLE_IDLE_TIMEOUT` sans saisie (défaut 4 h ; `0` = jamais).
- **Supervision** : un administrateur suit une session en direct en lecture seule et peut la fermer.
- **Audit** : `ui:console.open` (avec `user: root` pour la console root).

<a id="journal-et-pastille-dactivite"></a>

## Journal et pastille d'activité

- **Journal d'audit** (`data/audit/audit.jsonl`, 0600) : un appel d'outil par ligne, chaînée à la précédente par SHA-256. Le contenu des fichiers écrits n'y figure jamais, les commandes y sont tronquées à 500 caractères. `laboxpilot audit verify` détecte une modification, une suppression ou une insertion. Le serveur refuse de démarrer sur un journal altéré.
- **Journal d'activité** (interface, menu Journal) : affichage repris de LogStream (une ligne par événement, badges UI/MCP et résultat, mots-clés colorés : erreurs, root, jetons, commandes sensibles, outils MCP, chemins `/work`), densité normale ou compacte, filtre texte et « erreurs seulement ». Suivi en direct comme `tail -f` par Server-Sent Events (`GET /api/audit/stream`) : un instantané puis chaque nouvel événement, sans rafraîchir ; la connexion est renouvelée toutes les 10 minutes (session revérifiée). Un reverse proxy ne doit pas mettre la réponse en tampon (Traefik ne le fait pas ; nginx : en-tête `X-Accel-Buffering: no` déjà envoyé).
- **Pastille d'activité** (interface, cartes des Instances) : chaque instance porte une pastille éteinte au repos, qui s'allume environ 100 ms à chaque appel MCP d'un assistant, en vert (succès), ambre (sortie non nulle), rouge (erreur) ou violet (`as_root`) ; légende en tête de la vue. Info-bulle : dernier appel, résultat, heure, jeton, durée. Même flux SSE que le journal, donc mêmes droits ; l'appel est signalé à sa fin (l'audit est écrit après l'appel), ce qui ne se voit que pour les commandes longues. Les actions de l'interface n'allument pas la pastille.

<a id="acces-mcp-et-jetons"></a>

## Accès MCP et jetons

Chaque instance a son point d'entrée MCP, `https://<PUBLIC_URL>/mcp/<instance>`, protégé par un jeton Bearer `lbp_…`. Bouton **Assistant** de la carte : jeton limité à l'instance, instructions par client, et liste des jetons qui donnent accès à l'instance (limités à elle ou à toutes), révocables sur place (propriétaire du jeton ou administrateur ; révoquer le jeton tout juste créé efface aussi son affichage) (voir le tableau « Clients MCP » du [README](../README.md#clients-mcp)). Les jetons se gèrent dans Paramètres › Jetons MCP ou par la CLI.

- **Jetons** : 256 bits, conservés hachés (SHA-256) dans `data/.tokens.json` (0600), limités à des instances, expiration possible, révocables.
- **Outils** : `exec`, `read_file`, `write_file`, `list_dir` (détail dans le [README](../README.md#outils-mcp)). Un jeton ne peut gérer ni les jetons ni les comptes.

<a id="parametres"></a>

## Paramètres

Roue crantée de la barre du haut : fenêtre modale à onglets, comme upandown. `/account`, `/tokens` et `/users` ouvrent directement l'onglet correspondant.

- **Mon compte** : profil, mot de passe des comptes locaux.
- **Jetons MCP** : création, révocation (voir [Accès MCP et jetons](#acces-mcp-et-jetons)).
- **Général** (administrateurs) : configuration lue, maximums RAM / vCPU par instance (voir [Instances et interface](#instances-et-interface)), état du systemctl de remplacement en cache (« Vérifier maintenant »).
- **Utilisateurs** (administrateurs) : validation des comptes en attente (compteur sur la roue), rôles.
- **Adresses** (administrateurs) : adresses d'exposition des ports (voir [Ports](#ports-publies-et-adresses-dexposition)).
- **Maintenance** (administrateurs) : orphelins, purge du journal et des sessions (voir ci-dessous).

<a id="maintenance-orphelins"></a>

## Maintenance (orphelins)

Paramètres › Maintenance (administrateurs) : inventaire de ce que laBoxPilot a laissé sur l'hôte Docker sans instance pour s'en servir, et purge d'une sélection (`GET /api/admin/orphans`, `POST /api/admin/orphans/purge`, audit `ui:maintenance.purge`). Seuls les objets de laBoxPilot sont examinés : images `laboxpilot-snap/*`, volumes `laboxpilot-*`, réseaux et conteneurs portant le label `laboxpilot.managed=true` (les conteneurs du déploiement compose, sans label d'instance, sont ignorés).

- **Snapshots d'instances supprimées** sur lesquels ne tourne aucune instance (taille de couche affichée).
- **Volumes** `laboxpilot-*` montés par aucune instance et dont le nom ne revient à aucune instance existante (`laboxpilot-<instance>-…`) : `/work` et volumes supplémentaires d'instances supprimées sans purge.
- **Réseaux propres** d'instances supprimées ; **réseaux partagés** sans instance reliée (décochés par défaut).
- **Conteneurs** laBoxPilot sans instance ; **instances** dont le conteneur a disparu (décochées par défaut ; la purge les retire de la liste sans toucher volumes ni snapshots).

L'inventaire est refait au moment de la purge : un élément redevenu utilisé est ignoré. La case « Purger » de la suppression d'une instance supprime `/work`, les volumes `laboxpilot-<nom>-…` et les snapshots de l'instance (sauf ceux dont part une autre instance).

**Journal et sessions** (même onglet) : pour repartir à zéro, vide le journal d'activité et/ou supprime les enregistrements des sessions de console, avec le volume de chacun affiché et une confirmation (`GET /api/admin/traces`, `POST /api/admin/traces/purge` avec `{"audit":true,"recordings":true}`). Le journal repart d'une chaîne de hachage neuve dont la première entrée, `ui:maintenance.traces`, trace la purge (qui, quand, combien). Les sessions de console en cours et leurs enregistrements sont gardés ; les vues Journal ouvertes se rechargent d'elles-mêmes.

<a id="authentification-et-oidc"></a>

## Authentification et OIDC

`AUTH_MODE` : `local` (comptes locaux ; premier compte = administrateur), `oidc`, `both` ou `none` (un reverse proxy authentifie). Inscriptions locales : `REGISTRATION` = `closed`, `approval` ou `open`.

- **OIDC** : flux code d'autorisation avec PKCE (S256) et nonce ; client confidentiel (`OIDC_CLIENT_SECRET`, envoyé en `client_secret_basic`) ou public (PKCE seul). Découverte par `OIDC_ISSUER`, retour sur `OIDC_REDIRECT_URL` (`…/auth/callback`).
- **Groupes et rôles** : `OIDC_SCOPES` (défaut `openid profile email groups`), `OIDC_GROUPS_CLAIM` (défaut `groups`), `OIDC_ALLOWED_GROUPS` (accès), `OIDC_ADMIN_GROUPS` / `OIDC_ADMIN_EMAILS` (administrateurs). `OIDC_NAME` : libellé du bouton ; `OIDC_LOGOUT` (défaut `true`) : déconnexion aussi chez le fournisseur.
- **Secret** : dans le `.env` (`chmod 600 .env`) ou par `OIDC_CLIENT_SECRET_FILE` (chemin lu dans le conteneur).
- Les jetons MCP ne passent pas par OIDC : l'accès MCP reste un jeton Bearer.

<a id="securite"></a>

## Sécurité

- **Jetons** : 256 bits, conservés hachés (SHA-256) dans `data/.tokens.json` (0600), limités à des instances, expiration possible, révocables.
- **Instances** : utilisateur non-root, toutes les capacités retirées, `no-new-privileges`, jamais `--privileged`, `init`, limites de mémoire, de CPU et de processus, journaux Docker bornés.
- **Journal d'audit** (`data/audit/audit.jsonl`, 0600) : un appel d'outil par ligne, chaînée à la précédente par SHA-256. Le contenu des fichiers écrits n'y figure jamais, les commandes y sont tronquées à 500 caractères. `laboxpilot audit verify` détecte une modification, une suppression ou une insertion. Le serveur refuse de démarrer sur un journal altéré.
- **Conteneur du serveur** : distroless, non-root, système de fichiers en lecture seule, `cap_drop: [ALL]`.

<a id="limites-connues-et-durcissement"></a>

## Limites connues et durcissement

### Limites connues

- **Le proxy Docker filtre par route, pas par contenu.** `docker-socket-proxy` autorise ou refuse « créer un conteneur », mais ne regarde pas ce qu'on lui demande de créer. Un serveur laBoxPilot compromis pourrait donc demander un conteneur privilégié et en sortir. Le code n'en crée jamais, mais ce n'est pas une barrière technique.
- **Les instances autorisées voient le réseau local.** Un réseau sans accès Internet n'a aucune sortie ; un réseau autorisé sort en NAT vers Internet comme vers le LAN. À filtrer côté hôte (voir le durcissement ci-dessous).
- **L'audit est écrit après l'appel.** Si le serveur s'arrête pendant une commande, celle-ci peut manquer au journal.
- **Pas d'OAuth côté MCP** : l'accès se fait avec un jeton Bearer en en-tête. Les clients qui n'acceptent qu'OAuth (ChatGPT, application web) ne peuvent pas se connecter ; voir « Clients MCP » dans le [README](../README.md#clients-mcp).

### Durcissement recommandé

1. **Docker rootless dédié aux instances** : faire tourner un second démon Docker sans privilèges (utilisateur non-root) et pointer `docker-proxy` dessus. Un conteneur évadé ou un serveur compromis n'obtient alors que les droits de cet utilisateur, pas ceux de root.
2. **Filtrer le réseau des instances** : fixer un `default-address-pools` dédié dans `daemon.json` et refuser depuis ces plages l'accès aux réseaux privés de l'hôte, par exemple avec une règle `iptables` dans la chaîne `DOCKER-USER`. À adapter à votre réseau et à tester avant de s'y fier.
3. **TLS** devant le service (Traefik, Caddy, nginx) et rien d'autre d'exposé que `/mcp/<instance>`.
