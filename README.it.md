# ProxStash

**Backup dei tuoi host Proxmox dal tuo computer, con interfaccia grafica e senza installare nulla sugli host.**

[English](README.md)

ProxStash si collega a Proxmox VE e Proxmox Backup Server via SSH e ne salva la configurazione in una cartella, una condivisione Samba, un server SFTP o uno spazio S3. Usa solo programmi già presenti in Proxmox e non lascia nulla sugli host.

## Che cosa fa

- **Configurazione dell'host**: tutta `/etc` (con `/etc/pve` o `/etc/proxmox-backup`), database del cluster, chiavi SSH di root, cron, script in `/usr/local`, più un inventario di dischi, ZFS, LVM, rete, pacchetti e hardware
- **Cluster e Ceph**: Corosync, pool, mappa CRUSH, OSD e dischi, monitor, utenti Ceph con le loro chiavi
- **VM e container** (facoltativo): copie complete con `vzdump`, trasmesse direttamente alla destinazione
- **Molti host insieme**: incolli un elenco di nomi e indirizzi; girano fino a cinque backup alla volta
- **Sfogliare, estrarre, confrontare** i backup e vedere che cosa è cambiato tra due date
- **Ripristino guidato** dei file di configurazione: vedi che cosa cambia sull'host, rimetti solo ciò che scegli e puoi annullare
- **Più destinazioni** per ogni backup, cifratura facoltativa nel formato aperto [age](https://age-encryption.org), pianificazione e regole di conservazione

## Avvio

Scarica il pacchetto per il tuo sistema dalla [pagina Releases](https://github.com/l4zz4r0/proxstash/releases). Su Linux:

    tar xzf proxstash-linux-x64.tar.gz
    ./proxstash

Poi *Impostazioni, Aggiungi al menu*. Per Windows e macOS vedi il [README in inglese](README.md#install).

## Da sapere

- **Il ripristino guidato vale per i normali file di configurazione.** Rete, dischi, accessi, cluster e macchine virtuali si ripristinano a mano: [guida in inglese](docs/restore.md). Provalo prima di averne bisogno.
- Chiudendo la finestra il programma si chiude, dopo aver finito i backup in corso. I backup pianificati partono solo mentre è aperto, a meno di attivare *Backup in sottofondo*.
- I backup contengono chiavi private e hash delle password. La cifratura è spenta finché non la attivi.
- Il contenuto dei datastore PBS non viene copiato: solo la configurazione.

Se usavi ProxCustode, il nome precedente, al primo avvio ProxStash ne riprende da solo host, backup e impostazioni.

Licenza [MIT](LICENSE). Progetto indipendente, non affiliato a Proxmox Server Solutions GmbH.
