# laBoxPilot : FAQ

Questions courantes, par thème. Le détail de chaque fonction est dans le [guide des fonctions](fonctions.md).

- [Généralités](#generalites)
- [Root, systemctl et services](#root-systemctl-et-services)
- [Réseaux et accès Internet](#reseaux-et-acces-internet)
- [Ports et adresses d'exposition](#ports-et-adresses-dexposition)
- [Volumes et données](#volumes-et-donnees)
- [Snapshots et Time navigator](#snapshots-et-time-navigator)
- [MCP, jetons et assistants](#mcp-jetons-et-assistants)
- [Console, journal et supervision](#console-journal-et-supervision)
- [Administration, authentification](#administration-authentification)

<a id="generalites"></a>

## Généralités

### À quoi sert laBoxPilot ?

À donner à un assistant IA une machine Linux complète où il peut tout faire (installer, compiler, lancer des services), sans lui donner accès au poste ou au serveur de l'utilisateur. Chaque instance est un conteneur Docker durci, joignable par MCP avec un jeton qui ne vaut que pour elle. L'interface web sert à l'administrateur à créer, configurer, sauvegarder et superviser ces instances.

### Où voir la version de laBoxPilot ?

En bas du menu latéral, **À propos** : version, révision, date de construction, Go, authentification, MCP, et l'hôte Docker (moteur, système, noyau, ressources). La version est celle du code (tableau « Versions » du README), avec la date du build ; `LABOXPILOT_VERSION` (et `LABOXPILOT_COMMIT`, `BUILD_DATE`) dans le `.env` la remplace au `docker compose build`. Voir [Menu latéral et À propos](fonctions.md#menu-lateral-et-a-propos).

### Pourquoi des conteneurs et pas des VM ?

Coût et vitesse : une instance démarre en quelques secondes et ne consomme que ce qu'elle utilise. L'isolation repose sur le noyau partagé (espaces de noms, capacités retirées, `no-new-privileges`, utilisateur non-root, limites cgroups). C'est moins étanche qu'un hyperviseur : voir les [limites connues](fonctions.md#limites-connues-et-durcissement) et le durcissement recommandé (Docker rootless dédié, filtrage `DOCKER-USER`).

### Quelle analogie avec un environnement VMware ?

Grossièrement : la vue Instances et la modale de configuration tiennent le rôle de vCenter (inventaire, ressources, cycle de vie, console, snapshots) ; les réseaux suivent un modèle de segments NSX (un segment propre par instance, des segments partagés internes pour l'est-ouest, une seule porte de sortie par instance) ; le Time navigator est un gestionnaire de snapshots qui sait aussi restaurer la configuration matérielle d'époque.

### Peut-on changer la RAM ou les vCPU d'une instance qui tourne ?

Oui, dans l'onglet « Ressources » de la configuration (propriétaire ou administrateur) : mémoire, vCPU et nombre de processus passent par `docker update`, sans recréation ni redémarrage, comme une modification à chaud de vCPU/RAM sur une VM. Docker refuse une mémoire inférieure à ce que l'instance consomme déjà. La limite mémoire + swap suit (double de la mémoire).

### Quels sont les maximums de ressources par instance ?

Par défaut, la RAM physique de l'hôte Docker moins 10 % et tous ses vCPU. Le `.env` peut les fixer au lancement (`INSTANCE_MAX_MEMORY_MB` en Mo, `INSTANCE_MAX_CPUS`). Un administrateur peut les changer dans Paramètres › Général, ce qui l'emporte sur le `.env` (jamais au-delà du physique ; vide = revenir au défaut). Ils s'appliquent à la création, à la restauration et à la modification à chaud ; une instance existante déjà au-delà n'est pas touchée. À la restauration, des ressources de snapshot au-delà des maximums sont signalées et décochées : l'instance garde alors ses ressources actuelles.

### Pourquoi le conteneur est-il « recréé » si souvent ?

Docker ne modifie pas à chaud les capacités, les sysctls, les ports publiés ni les montages d'un conteneur existant. Pour root, Forward, systemctl, ports et volumes, laBoxPilot prend donc un snapshot automatique, recrée le conteneur à partir de lui avec la nouvelle configuration et le redémarre s'il tournait. Fichiers, paquets et `/work` sont conservés ; les processus en cours et les consoles ouvertes sont coupés. Les réseaux partagés, eux, se branchent à chaud.

<a id="root-systemctl-et-services"></a>

## Root, systemctl et services

### Quelle différence entre l'interrupteur Root et les « capacités root » ?

Ce sont deux choses distinctes :

- les **capacités root** sont une propriété du conteneur : la liste `CHOWN DAC_OVERRIDE FOWNER FSETID SETUID SETGID SETFCAP KILL AUDIT_WRITE SYS_CHROOT` rendue au conteneur à sa création (toutes dans le jeu par défaut de Docker). Sans elles, même un processus root du conteneur ne peut pas changer un propriétaire de fichier ou changer d'utilisateur ;
- le **droit Root** est une autorisation donnée aux personnes et aux assistants : ouvrir une « Console root » ou lancer `exec` avec `as_root: true` (`docker exec -u root`).

L'utilisateur `agent` n'hérite jamais de ces capacités, qu'elles soient présentes ou non.

### Pourquoi l'interrupteur systemctl a-t-il besoin des capacités root mais pas du droit Root ?

Parce que c'est `lbp-boot`, processus principal du conteneur lancé en root, qui démarre les services activés. Un démon comme nginx, sshd ou postgresql a besoin de ces capacités pour faire son travail : changer d'utilisateur (`SETUID`/`SETGID`) vers `www-data` ou `postgres`, prendre ses fichiers (`CHOWN`), se cloisonner (`SYS_CHROOT` pour sshd). Ces services tournent pour le compte du conteneur, pas pour celui d'une personne. Activer systemctl donne donc les capacités au conteneur sans autoriser personne à taper des commandes en root : on peut avoir des services qui tournent sur une instance où l'assistant reste `agent`.

### Que fait l'activation de systemctl selon la distribution ?

laBoxPilot lit `/etc/os-release` du conteneur et, si le systemctl de remplacement n'est pas déjà là, l'installe :

| Famille | Python 3 | systemctl d'origine |
|---|---|---|
| Debian, Ubuntu | `apt-get install python3` | mis de côté par `dpkg-divert` |
| Fedora, RHEL et dérivées | `dnf` (ou `yum`) `install python3` | renommé en `systemctl.systemd` s'il existe |
| openSUSE, SLES | `zypper install python3` | idem |
| Arch | `pacman -Sy python` | idem |

Puis le serveur copie dans le conteneur `systemctl3.py` (docker-systemctl-replacement, version figée, vérifié par SHA-256, mis en cache dans `DATA_DIR/boot` : l'instance ne télécharge rien pour lui) et `lbp-boot`. Le gestionnaire de paquets a besoin de l'accès Internet de l'instance. La confirmation affiche les commandes exactes et leur équivalent Dockerfile, réutilisable pour construire une image qui l'embarque d'office. Les images Debian et Ubuntu de laBoxPilot l'ont déjà : rien n'est installé pour elles.

### Pourquoi Alpine n'est-elle pas prise en charge par systemctl ?

Alpine utilise OpenRC, et ses paquets ne livrent pas d'unit files systemd. Le systemctl de remplacement lit justement ces unit files : il n'aurait rien à démarrer. L'activation est refusée avec cette explication. Toute distribution non reconnue ou sans `/etc/os-release` est refusée de la même façon.

### Un service installé par apt démarre-t-il tout seul ?

`apt install` l'active (`enable`) comme sur une Debian classique, mais ne le démarre pas : lancer `systemctl start <service>` la première fois. Ensuite, avec systemctl actif, il repart à chaque démarrage du conteneur, après une recréation ou une restauration, et s'arrête proprement (`systemctl halt`) à l'arrêt.

### Retirer Root coupe-t-il les services ?

Non. Retirer Root ne recrée pas le conteneur : il garde ses capacités et `lbp-boot` continue de relancer les services activés. Seules les commandes root (console root, `as_root`) sont refusées. Pour arrêter le démarrage des services, couper l'interrupteur systemctl.

### Les paquets installés en root survivent-ils ?

Ils vivent dans la couche inscriptible du conteneur : ils survivent aux arrêts, aux recréations et aux restaurations (snapshot automatique), mais disparaissent avec l'instance, sauf snapshot gardé. Pour un outil commun à toutes les instances, l'ajouter à l'image (`EXTRA_PACKAGES`).

<a id="reseaux-et-acces-internet"></a>

## Réseaux et accès Internet

### Comment sont organisés les réseaux ?

Sur le modèle de segments NSX. Chaque instance a un **réseau propre** `laboxpilot-<nom>`, réservé à elle et seul à pouvoir sortir sur Internet. Les **réseaux partagés** `lbpnet-<nom>`, créés dans la vue Topologie, relient des instances entre elles (est-ouest) et sont toujours internes. Sur un même réseau, les instances se joignent par le nom de leur conteneur (`laboxpilot-<nom>`).

### Pourquoi une nouvelle instance n'a-t-elle pas Internet ?

Tous les réseaux sont créés en `internal` : ni passerelle ni NAT. Un administrateur ouvre l'accès par l'interrupteur « Internet » de la carte ou dans la vue Topologie. Ouvert, le réseau sort en NAT vers Internet mais aussi vers le LAN de l'hôte : à filtrer côté hôte si nécessaire.

### Pourquoi ne peut-on pas ouvrir Internet sur un réseau partagé ?

Pour garder une seule porte de sortie par instance, contrôlable instance par instance. Un réseau partagé ouvert donnerait Internet à toutes les instances qui y sont branchées. Les réseaux partagés créés avant ce modèle et déjà ouverts sont signalés « ⚠ Internet » : leur interrupteur ne sert plus qu'à les couper.

### Peut-on brancher une instance sur le réseau propre d'une autre ?

Non. Les rattachements de ce type faits avant le modèle actuel restent actifs mais sont marqués « hérité ». Pour les remplacer : créer un réseau partagé, y brancher les deux instances, puis décocher l'ancien rattachement.

### Pourquoi la bascule de l'accès Internet coupe-t-elle les connexions ?

Docker ne change pas l'option `internal` d'un réseau existant. laBoxPilot détache les conteneurs, recrée le réseau avec la même plage et les rattache dans l'ordre de leurs adresses. Chaque conteneur retrouve en général la sienne, sans garantie : se fier au nom DNS, pas à l'IP.

### À quoi sert l'interrupteur Forward ?

À faire d'une instance un routeur, un pare-feu ou une passerelle : `net.ipv4.ip_forward=1` dans son espace réseau et capacités `NET_ADMIN NET_RAW` pour les commandes root. Les autres instances ne passent pas par elle d'office : leur route par défaut reste la passerelle Docker de leur réseau. Un reverse proxy n'en a pas besoin.

<a id="ports-et-adresses-dexposition"></a>

## Ports et adresses d'exposition

### Quelle adresse d'écoute choisir pour un port publié ?

- `127.0.0.1` (défaut) : joignable depuis l'hôte seulement (reverse proxy local, tunnel SSH).
- une **adresse nommée** (Paramètres › Adresses) ou détectée : le port n'écoute que sur cette interface de l'hôte, par exemple le LAN.
- `0.0.0.0` : toutes les interfaces, sans passer par le reverse proxy ni l'authentification de laBoxPilot. Signalé en ambre.

### Pourquoi un port est-il refusé ou marqué « port déjà utilisé » ?

Deux publications entrent en conflit si elles ont le même port hôte, le même protocole et la même adresse, **ou si l'une des deux est en `0.0.0.0`**. `0.0.0.0` écoute sur toutes les adresses de l'hôte : il occupe le port sur 127.0.0.1, sur le LAN et sur toute adresse nommée. Un `0.0.0.0:8080` d'une instance bloque donc un `127.0.0.1:8080` d'une autre, et inversement. Le conflit avec un port publié par laBoxPilot est refusé avant toute recréation ; un port pris hors laBoxPilot fait échouer le démarrage, et l'ancien conteneur est remis.

### Pourquoi un port est-il grisé (verrouillé) lors d'une restauration dans une nouvelle instance ?

- les ports publiés sont réservés aux administrateurs : pour un utilisateur, la ligne reste visible mais non modifiable (« réservé aux administrateurs ») ;
- une ligne décochée grise ses champs adresse et port ;
- si le port d'origine est déjà publié (même adresse ou `0.0.0.0`), il est marqué « port déjà utilisé » et laBoxPilot propose le premier port voisin libre, modifiable. Changer d'adresse refait la recherche.

En restauration sur place (Time navigator, « Restaurer ce point »), un port publié depuis par une autre instance est **bloquant** : la restauration est refusée et la ligne signalée.

### Mes ports ne répondent pas alors qu'ils sont publiés. Pourquoi ?

Docker ne publie pas de port sur un réseau `internal`. Si le réseau propre de l'instance n'a pas l'accès Internet, ses ports sont inopérants (pastilles barrées dans la vue Topologie) ; ils reviennent dès que l'accès est ouvert.

### laBoxPilot ne voit pas les IP de mon hôte. Pourquoi ?

laBoxPilot tourne dans un conteneur et ne voit pas les interfaces de l'hôte. Au démarrage (`HOST_ADDR_DETECT=true`) ou à la demande (Paramètres › Adresses), il lance un conteneur jetable en réseau `host`, sans capacités, qui lit `/proc/net`. Ponts Docker et veth sont écartés. Une adresse peut aussi être saisie et nommée à la main.

<a id="volumes-et-donnees"></a>

## Volumes et données

### Où l'assistant doit-il travailler ?

Dans `/work`. C'est le seul dossier accessible aux outils de fichiers MCP (`read_file`, `write_file`, `list_dir`) et il survit à tout : recréation, restauration, suppression de l'instance sans purge. `exec`, lui, est un shell complet dans le conteneur.

### Les snapshots contiennent-ils `/work` ?

Non. Un snapshot est un `docker commit` de la couche inscriptible (paquets, `/etc`, `/home/agent`). `/work` est un volume, persistant par lui-même, à sauvegarder à part.

### Peut-on monter un dossier de l'hôte ?

Oui, pour un administrateur : sur `/work` (sous-dossier de `WORK_ROOT`) ou en volume supplémentaire (sous une racine de `BIND_ROOTS`). Le dossier doit exister et appartenir à l'uid 1000. Il n'est jamais effacé, même avec une purge. Les utilisateurs ne montent que des volumes Docker `laboxpilot-<instance>-…`.

<a id="snapshots-et-time-navigator"></a>

## Snapshots et Time navigator

### Supprimer une instance supprime-t-il ses snapshots ?

Non, sauf avec la purge (case « Purger » ou `instance rm --purge`). Sans purge, les snapshots restent visibles de leur propriétaire et servent à recréer l'instance (Source « snapshot » de « Nouvelle instance »). La purge efface aussi `/work` et les volumes `laboxpilot-<nom>-…`, mais garde les snapshots dont part une autre instance. Les restes sans instance se retrouvent dans Paramètres › Maintenance.

### Une restauration garde-t-elle les adresses IP ?

Non. Le conteneur est recréé et rattaché à ses réseaux sans IP fixe : Docker ne réserve pas l'adresse d'un conteneur arrêté, une IP fixe ferait échouer la restauration (« Address already in use »). Le nom DNS du conteneur (`laboxpilot-<nom>`) reste valable : c'est lui qu'il faut utiliser entre instances.

### Pourquoi certains snapshots sont-ils marqués « fichiers seulement » ?

Depuis le Time navigator (PR 33), chaque snapshot enregistre la configuration complète de l'instance (label `laboxpilot.snapshot.config`). Les snapshots pris avant n'ont que le système de fichiers : ils se restaurent avec la configuration actuelle de l'instance, sans diff de configuration.

### Que restaure exactement « Restaurer ce point » ?

Le système de fichiers du snapshot et la configuration d'époque : ressources, outils MCP, root, Forward, ports, `/work`, volumes supplémentaires, réseaux partagés et accès Internet du réseau propre. L'état courant est d'abord figé dans un snapshot automatique : la restauration se défait depuis la même frise. Un réseau partagé supprimé depuis peut être recréé à l'identique. Un utilisateur ne peut pas restaurer les éléments réservés aux administrateurs.

### Quelle différence entre « Cloner » et « Restaurer dans une nouvelle instance » ?

« Cloner » (onglet Snapshots) crée une instance depuis le système de fichiers du snapshot, la configuration se choisissant comme pour une création. « Restaurer dans une nouvelle instance » (Time navigator) reprend en plus, au choix, la configuration enregistrée : root, Forward, ports, réseaux partagés, accès Internet, volumes supplémentaires. Dans les deux cas l'instance d'origine n'est pas touchée et `/work` est un nouveau volume vide.

### Combien de snapshots sont gardés ?

`SNAPSHOT_MAX` (défaut 5) par instance. Au-delà, les automatiques les plus anciens non utilisés sont supprimés ; les manuels jamais (la création est refusée quand la limite est atteinte sans automatique supprimable).

<a id="mcp-jetons-et-assistants"></a>

## MCP, jetons et assistants

### Comment connecter un assistant à une instance ?

Bouton « Assistant » de la carte : il crée un jeton limité à l'instance et donne les instructions pour le client choisi (Claude Code, claude.ai, Codex, Gemini CLI, VS Code…). Le point d'entrée est `https://<PUBLIC_URL>/mcp/<instance>`, le jeton passe en en-tête `Authorization: Bearer lbp_…`.

### Pourquoi l'application ChatGPT ne peut-elle pas se connecter ?

Elle n'accepte que OAuth ou aucune authentification, pas un jeton Bearer statique. laBoxPilot n'implémente pas OAuth côté MCP.

### Le jeton s'affiche une seule fois : est-ce normal ?

Oui. Il n'est conservé que haché (SHA-256). Perdu, il se révoque et se recrée (Paramètres › Jetons MCP).

### Que peut faire un assistant avec un jeton ?

Appeler les outils MCP de l'instance (`exec`, `read_file`, `write_file`, `list_dir`, selon la liste autorisée pour l'instance), et `exec` en root seulement si l'accès root est autorisé. Il ne peut ni gérer les jetons, ni les comptes, ni la configuration des instances.

<a id="console-journal-et-supervision"></a>

## Console, journal et supervision

### Fermer l'onglet de la console tue-t-il la session ?

Non : la session est détachée et reste sur le serveur. On s'y rattache depuis le menu Sessions. Elle se ferme après `CONSOLE_DETACHED_TIMEOUT` sans onglet (1 h) ou `CONSOLE_IDLE_TIMEOUT` sans saisie (4 h).

### Les consoles sont-elles enregistrées ?

Oui, toujours la sortie (asciicast v2, empreinte SHA-256), rejouable depuis Sessions. La saisie clavier seulement si `CONSOLE_RECORD_INPUT=true`, déconseillé (mots de passe compris).

### Que signifie la pastille de couleur sur une carte ?

Un flash d'environ 100 ms à chaque appel MCP : vert succès, ambre code de sortie non nul, rouge erreur, violet commande en root. Elle s'allume à la fin de l'appel. Les actions de l'interface ne l'allument pas.

### Le journal d'audit peut-il être modifié ?

Chaque ligne est chaînée à la précédente par SHA-256. `laboxpilot audit verify` détecte modification, suppression ou insertion, et le serveur refuse de démarrer sur un journal altéré. Le contenu des fichiers écrits n'y figure jamais ; les commandes sont tronquées à 500 caractères.

<a id="administration-authentification"></a>

## Administration, authentification

### Que contient Paramètres › Maintenance ?

L'inventaire de ce que laBoxPilot a laissé sur l'hôte sans instance pour s'en servir : snapshots d'instances supprimées, volumes `laboxpilot-*` non montés, réseaux propres d'instances supprimées, réseaux partagés vides, conteneurs et instances orphelins. La purge porte sur une sélection et refait l'inventaire au dernier moment. Seuls les objets de laBoxPilot sont examinés. La section « Journal et sessions » vide aussi le journal d'activité et les enregistrements des sessions de console terminées ; une seule entrée subsiste, celle qui trace la purge.

### Comment configurer OIDC ?

`AUTH_MODE=oidc` (ou `both` avec les comptes locaux), puis `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` et `OIDC_REDIRECT_URL` (`https://<hôte>/auth/callback`). Flux code d'autorisation avec PKCE et nonce ; un client confidentiel envoie son secret en `client_secret_basic`. Les rôles viennent des groupes : `OIDC_ALLOWED_GROUPS` pour l'accès, `OIDC_ADMIN_GROUPS` ou `OIDC_ADMIN_EMAILS` pour les administrateurs. Secret dans le `.env` en `chmod 600`.

### Qui devient administrateur ?

En comptes locaux, le premier compte créé (ou `ADMIN_USER`/`ADMIN_PASSWORD`). En OIDC, les membres de `OIDC_ADMIN_GROUPS` ou les adresses de `OIDC_ADMIN_EMAILS`. Avec `REGISTRATION=approval`, les nouveaux comptes attendent une validation dans Paramètres › Utilisateurs.
