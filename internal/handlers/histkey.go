package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sync"
	"time"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/history"
)

// D162: the history of a cluster is keyed by its Proxmox VE Cluster ID ("cid:<id>"), read from
// /cluster/status, so renaming the cluster in Settings keeps its series. A standalone node (no cluster entry) and
// a cluster that does not report the id keep the label as key, as before. The first time the id is seen, the rows
// stored under the label are relinked to it (history.LinkCluster).

type histLinker interface {
	LinkCluster(label, key string, now time.Time) (moved, kept int64, err error)
	ClusterLink(label string) (string, bool, error)
}

type clusterStatusReader interface {
	GetClusterStatus() (json.RawMessage, error)
}

var _ histLinker = (*history.Store)(nil)

// errHistKeyUnknown: the cluster could not be asked and was never linked. Collectors skip the round rather
// than write under the label (that would split the series once the id is known).
var errHistKeyUnknown = errors.New("chiave dello storico non nota: cluster non raggiungibile e mai collegato")

var clusterIDPattern = regexp.MustCompile(`^[a-z0-9]{8,64}$`)

// parseClusterID returns the Cluster ID from /cluster/status; "" when there is no cluster entry (standalone
// node) or the entry has no valid id (Proxmox VE before 9.3). An unreadable answer is an error.
func parseClusterID(raw json.RawMessage) (string, error) {
	var entries []map[string]interface{}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return "", errors.New("stato del cluster non valido")
	}
	for _, e := range entries {
		if typ, _ := e["type"].(string); typ != "cluster" {
			continue
		}
		id, _ := e["cluster-id"].(string)
		if !clusterIDPattern.MatchString(id) {
			return "", nil
		}
		return id, nil
	}
	return "", nil
}

const histKeyTTL = 30 * time.Minute

type histKeyEntry struct {
	key string
	at  time.Time
}

var histKeys = struct {
	mu sync.Mutex
	m  map[string]histKeyEntry
}{m: map[string]histKeyEntry{}}

func resetHistKeys() {
	histKeys.mu.Lock()
	histKeys.m = map[string]histKeyEntry{}
	histKeys.mu.Unlock()
}

// historyKey returns the key under which the cluster's history is stored. st may be nil (no database): the
// key is then computed without linking.
func historyKey(st histLinker, cl config.ClusterConfig, c clusterStatusReader, now time.Time) (string, error) {
	ck := fmt.Sprintf("%s\x00%s\x00%p", cl.Label, cl.URL, st)
	histKeys.mu.Lock()
	e, ok := histKeys.m[ck]
	histKeys.mu.Unlock()
	if ok && now.Sub(e.at) < histKeyTTL && now.Sub(e.at) >= 0 {
		return e.key, nil
	}
	key, err := resolveHistKey(st, cl, c, now)
	if err != nil {
		return "", err
	}
	histKeys.mu.Lock()
	histKeys.m[ck] = histKeyEntry{key, now}
	histKeys.mu.Unlock()
	return key, nil
}

func resolveHistKey(st histLinker, cl config.ClusterConfig, c clusterStatusReader, now time.Time) (string, error) {
	raw, err := c.GetClusterStatus()
	if err == nil {
		var id string
		if id, err = parseClusterID(raw); err == nil {
			if id == "" {
				return cl.Label, nil
			}
			key := history.ClusterKeyPrefix + id
			if st == nil {
				return key, nil
			}
			moved, kept, lerr := st.LinkCluster(cl.Label, key, now)
			if lerr != nil {
				return "", lerr
			}
			if moved > 0 || kept > 0 {
				log.Printf("storico %q: collegato al Cluster ID (%d righe spostate, %d lasciate sotto l'etichetta perché già presenti)", cl.Label, moved, kept)
			}
			return key, nil
		}
	}
	// the cluster cannot be asked now: use the link recorded earlier, without caching it
	if st != nil {
		if key, ok, lerr := st.ClusterLink(cl.Label); lerr == nil && ok {
			return key, nil
		}
	}
	return "", fmt.Errorf("%w (%v)", errHistKeyUnknown, err)
}

// linkerOf turns a possibly nil store into a histLinker that is nil when there is no database (a typed nil
// pointer inside the interface would be called and panic).
func linkerOf(st *history.Store) histLinker {
	if st == nil {
		return nil
	}
	return st
}

// historyKeyOrLabel is for readers (reports): when the key cannot be determined they read under the label,
// which is right for a cluster never linked and at worst shows less history.
func historyKeyOrLabel(st histLinker, cl config.ClusterConfig, c clusterStatusReader, now time.Time) string {
	key, err := historyKey(st, cl, c, now)
	if err != nil {
		log.Printf("storico %q: %v, leggo con l'etichetta", cl.Label, err)
		return cl.Label
	}
	return key
}
