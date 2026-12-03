package history

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

// D162: history rows are keyed by the Proxmox VE Cluster ID ("cid:<id>") instead of the label shown in the
// manager, so renaming a cluster no longer breaks its series. A standalone node has no Cluster ID and keeps the
// label as key. cluster_link remembers which label was linked to which key: the collectors use it when the
// cluster cannot be asked, instead of writing under the label and splitting the series again.

// ClusterKeyPrefix marks a key that is a Proxmox Cluster ID, never a label.
const ClusterKeyPrefix = "cid:"

// ClusterKeyPattern is a key built from a Cluster ID (measured on PVE 9.3.1: 20 characters [a-z0-9]).
var ClusterKeyPattern = regexp.MustCompile(`^cid:[a-z0-9]{8,64}$`)

// clusterTables are the tables with a `cluster` column. Constants of this package, never request data.
var clusterTables = []string{"inv_meta", "inv_node", "inv_group", "inv_gpu", "vm_use_day", "vm_use_meta", "gpu_use_day"}

func (s *Store) migrateClusterLink() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS cluster_link (
		label TEXT PRIMARY KEY, cluster_key TEXT NOT NULL, linked_at INTEGER NOT NULL)`)
	return err
}

// LinkCluster records that label belongs to the cluster key and moves the rows still stored under the label to
// the key, in one transaction. Nothing is ever deleted: a row that would collide with one already under the key
// (same day, same node...) stays under the label and is counted in kept. moved counts the rows relinked.
func (s *Store) LinkCluster(label, key string, now time.Time) (moved, kept int64, err error) {
	if !labelPattern.MatchString(label) || strings.HasPrefix(label, ClusterKeyPrefix) {
		return 0, 0, errors.New("history: invalid label")
	}
	if !ClusterKeyPattern.MatchString(key) {
		return 0, 0, errors.New("history: invalid cluster key")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, t := range clusterTables {
		res, err := tx.Exec(`UPDATE OR IGNORE `+t+` SET cluster=? WHERE cluster=?`, key, label)
		if err != nil {
			return 0, 0, err
		}
		n, _ := res.RowsAffected()
		moved += n
		var left int64
		if err := tx.QueryRow(`SELECT COUNT(*) FROM `+t+` WHERE cluster=?`, label).Scan(&left); err != nil {
			return 0, 0, err
		}
		kept += left
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO cluster_link (label, cluster_key, linked_at) VALUES (?,?,?)`,
		label, key, now.Unix()); err != nil {
		return 0, 0, err
	}
	return moved, kept, tx.Commit()
}

// ClusterLink returns the key last linked to label, if any.
func (s *Store) ClusterLink(label string) (string, bool, error) {
	var key string
	err := s.db.QueryRow(`SELECT cluster_key FROM cluster_link WHERE label=?`, label).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return key, true, nil
}
