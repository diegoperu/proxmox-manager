# Revisione delle pagine (voce 31): diagnosi del 2026-12-01

Metodo: anteprima con dati finti, 21 pagine × 5 temi + 390 px. **Controlli automatici su tutte** (contrasto con sfondi composti, nomi dei pulsanti, etichette dei campi, id doppi, testo sotto 11 px, scorrimento orizzontale, errori JS) e **lettura a occhio di 14 pagine** (Nodi, VM e container, Azioni di massa, Cluster, Gruppi, GPU, Ceph, Bilanciamento, Preparazione nodi, Utenti, Registro, Report). Non riviste a occhio in questo giro: Panoramica, Impostazioni, Aggiungi/Rimuovi nodo, Template avanzati, Nuova VM e Home (già riviste di recente).

## Cosa è a posto
- Contrasto: **0 problemi** in 21 pagine × 5 temi.
- Nessun pulsante o campo senza nome accessibile, nessun id doppio, nessun errore JS.
- Scorrimento orizzontale a 390 px: una sola causa (barra in alto); le tabelle scorrono nel loro riquadro.

## Stato dei problemi

| # | Problema | Stato |
|---|---|---|
| 1 | Apostrofi al posto degli accenti (255 occorrenze nei testi e nei messaggi del server) | **Fatto** (PR #105) |
| 2 | Inglese nell'interfaccia: azioni VM, stati, "Batch", "Provisiona VM", "VM & Container" | **Fatto** (PR #105) |
| 3 | Pagina Utenti con celle vuote | **Ritirato**: era un difetto dello script di prova (sovrascriveva la classe del ruolo su `<html>`); l'app è corretta. Anche le schermate vuote di GPU, Registro e VM erano lo stesso artefatto |
| 4 | Menu: "Nodi" e "Cluster" mostravano le stesse schede | **Fatto** (PR #106): una sola pagina Nodi; `#/cluster` rimanda a `#/nodes` |
| 5 | Terminologia mista (Ferme / spente / stopped, "VM & Container" / "VM e container") | **Fatto** in gran parte (PR #105: "Ferma", "In esecuzione", "VM e container"); resta "spenta/spento" in alcuni testi discorsivi di Bilanciamento e GPU, da valutare caso per caso |
| 6 | Preparazione nodi apre con 3 richieste simultanee e 3 risposte 429 ("un calcolo alla volta") | Aperto (media) |
| 7 | Bilanciamento: la colonna "Scarto" del piano è tagliata a 1440 px | Aperto (media) |
| 8 | Home: etichette dei riquadri a 10 px (minimo del progetto: 11) | Aperto (bassa) |
| 9 | Barra in alto a 390 px: il pulsante dell'utente esce di 7 px con più cluster | Aperto (bassa) |
| 10 | Utenti con un solo account: pagina spoglia, nessuna spiegazione dei ruoli | Aperto (bassa) |

## Regola per i testi nuovi
Italiano corrente, senza esotismi: restano snapshot, template, log, report, cluster, nodo, storage. Sempre gli accenti, mai l'apostrofo al loro posto (negli script che girano nelle VM resta ASCII).
