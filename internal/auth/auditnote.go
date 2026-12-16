package auth

import (
	"context"
	"sync"
)

// AuditNotes collects what a request did when it acts on several targets: the log gets one row for each of them
// instead of one row for the whole request.
type AuditNotes struct {
	mu    sync.Mutex
	notes []AuditNote
}

// AuditNote is the outcome on one target.
type AuditNote struct {
	Target string
	Status int
}

type auditNotesKey struct{}

// WithAuditNotes returns a context where NoteAudit works.
func WithAuditNotes(ctx context.Context) (context.Context, *AuditNotes) {
	n := &AuditNotes{}
	return context.WithValue(ctx, auditNotesKey{}, n), n
}

// NoteAudit adds one target. Outside an audited request it does nothing.
func NoteAudit(ctx context.Context, target string, status int) {
	if n, ok := ctx.Value(auditNotesKey{}).(*AuditNotes); ok {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.notes = append(n.notes, AuditNote{target, status})
	}
}

// List returns the notes in order.
func (n *AuditNotes) List() []AuditNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]AuditNote(nil), n.notes...)
}
