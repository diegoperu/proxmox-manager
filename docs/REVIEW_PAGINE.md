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
| 5 | Terminologia mista (Ferme / spente / stopped, "VM & Container" / "VM e container") | **Fatto** (PR #105 e seguente): una parola sola per lo stato delle VM, **"Spenta"** (badge, filtri, riepiloghi), con "In esecuzione" e "In pausa"; "ferma" resta solo per le schede GPU inattive e per i verbi ("restano ferme"); "VM e container" ovunque |
| 6 | Preparazione nodi apre con 3 richieste simultanee e 3 risposte 429 ("un calcolo alla volta") | **Fatto**: era in gran parte un artefatto (il mio script riapriva la pagina cinque volte di seguito); resta reale solo se si esce e si rientra in pochi secondi: le letture di Preparazione nodi e Bilanciamento ora riprovano da sole una volta dopo 3,5 s invece di mostrare un errore |
| 7 | Bilanciamento: la colonna "Scarto" del piano è tagliata a 1440 px | **Fatto**: la tabella del piano ora sta nel riquadro a 1440 px (da/a su due righe, "modo" su più righe) |
| 8 | Home: etichette dei riquadri a 10 px (minimo del progetto: 11) | **Fatto**: 11 px |
| 9 | Barra in alto a 390 px: il pulsante dell'utente esce di 7 px con più cluster | **Fatto**: nessuna uscita da 430 a 320 px |
| 10 | Utenti con un solo account: pagina spoglia, nessuna spiegazione dei ruoli | **Fatto**: riquadro "Cosa può fare ogni ruolo" |

## Regola per i testi nuovi
Italiano corrente, senza esotismi: restano snapshot, template, log, report, cluster, nodo, storage. Sempre gli accenti, mai l'apostrofo al loro posto (negli script che girano nelle VM resta ASCII).

## Chiusura del primo giro
Tutti i punti della diagnosi sono chiusi (1, 2, 4, 5, 6, 7, 8, 9, 10; il 3 era un artefatto). Un secondo giro può guardare le pagine non riviste a occhio (Panoramica, Impostazioni, Aggiungi/Rimuovi nodo, Template avanzati) quando serve.
