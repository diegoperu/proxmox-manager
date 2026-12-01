# Revisione delle pagine (voce 31): diagnosi del 2026-12-01

Metodo: anteprima con dati finti, 21 pagine x 5 temi + 390 px. **Controlli automatici su tutte** (contrasto con sfondi composti, nomi dei pulsanti, etichette dei campi, id doppi, testo sotto 11 px, scorrimento orizzontale, errori JS) e **lettura a occhio di 14 pagine** (Nodi, VM e container, Batch, Cluster, Gruppi, GPU, Ceph, Bilanciamento, Preparazione nodi, Utenti, Registro, Report e le pagine viste negli ultimi giorni). Non riviste a occhio in questo giro: Panoramica, Impostazioni, Aggiungi/Rimuovi nodo, Template avanzati, Nuova VM e Home (gia' riviste di recente).

## Cosa e' a posto
- Contrasto: **0 problemi** in 21 pagine x 5 temi.
- Nessun pulsante o campo senza nome accessibile, nessun id doppio, nessun errore JS.
- Scorrimento orizzontale a 390 px: una sola causa (barra in alto), le tabelle scorrono nel loro riquadro.

## Problemi, per gravita'
**Alta (visibili a ogni utente)** — punti 1 e 2 corretti nella PR #105; 4 (menu) in corso
1. **Apostrofi al posto degli accenti**: 102 occorrenze nei testi dell'interfaccia (`e'` 58, `piu'`, `gia'`, `puo'`, `Perche'`, `attivita'`, `capacita'`...), mentre i testi piu' recenti usano gli accenti (141 lettere accentate). Va uniformato agli accenti (non negli script dentro le VM, che devono restare ASCII). Rischio: test che confrontano le frasi.
2. **Inglese nell'interfaccia italiana**: Batch (azioni Start, Stop, Shutdown, Reboot; stati `running` / `stopped` nei badge di Batch e VM), "Snapshot" nella panoramica, pulsante **"Provisiona VM"** (-> "Crea la VM").
3. ~~**Utenti**: celle Ruolo e Azioni vuote~~ **RITIRATO**: era un difetto del mio script di prova (sovrascriveva la classe del ruolo su `<html>` e nascondeva i controlli); l'app mostra correttamente ruolo e azioni. Anche le schermate vuote di GPU, Registro e VM erano lo stesso artefatto.

**Media**
4. **Menu**: "Nodi" (Risorse) e "Cluster" (Operazioni) mostrano le stesse schede dei nodi; "Cluster" serve ad azioni (riavvio, spegnimento) ma il nome si confonde con "Tutti i cluster" e con il selettore. Tre voci di menu (Preparazione nodi, Aggiungi nodo, Rimuovi nodo) sono un ciclo di vita unico.
5. **Terminologia mista**: "Ferme" (filtro VM) / "spente" (Bilanciamento) / `stopped` (Batch); "VM & Container" (menu) / "VM e container" (Report).
6. **Preparazione nodi** apre con 3 richieste simultanee e 3 risposte 429 ("un calcolo alla volta"); Bilanciamento una: innocue ma sporche nel log e, se capita, la pagina puo' mostrare un errore.
7. **Bilanciamento**: la colonna "Scarto" della tabella del piano e' tagliata a 1440 px.

**Bassa**
8. **Home**: le etichette dei riquadri (VM, RAM assegnata, GPU) sono a 10 px (regola del progetto: minimo 11).
9. **Barra in alto a 390 px**: il pulsante dell'utente esce di 7 px con piu' cluster (presente da prima, su tutte le pagine).
10. Utenti con un solo account: la tabella e' molto spoglia (nessun testo che spieghi i ruoli).

## Da decidere con l'utente
- Menu (punto 4): unire "Nodi" e "Cluster" in una pagina con le azioni, oppure solo rinominare, oppure lasciare com'e'.
- Stati delle VM (punto 5): una parola sola per "spenta" (suggerito: "ferma", come nei filtri).
