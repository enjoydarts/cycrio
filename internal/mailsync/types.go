// Package mailsync lists bounded mail UID references without retrieving messages.
package mailsync

import (
	"context"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/secretstore"
	"time"
)

var (
	ErrInvalid     = mailaccounts.ErrInvalid
	ErrConflict    = mailaccounts.ErrConflict
	ErrNotFound    = mailaccounts.ErrNotFound
	ErrUnavailable = mailaccounts.ErrUnavailable
)

// AutomaticDiscoveryPageLimit bounds external discovery work even when a page
// contains no matching UID. Each adapter page examines at most 100 candidates.
const AutomaticDiscoveryPageLimit = 10

type Input struct {
	ExpectedVersion int64  `json:"expected_version"`
	RequestID       string `json:"request_id"`
	Since           string `json:"since"`
	Before          string `json:"before"`
	MaxMessages     int    `json:"max_messages"`
}
type Run struct {
	DiscoveryPageCount int        `json:"-"`
	Mode               string     `json:"mode"`
	ID                 string     `json:"id"`
	AccountID          string     `json:"account_id"`
	State              string     `json:"state"`
	Since              string     `json:"since"`
	Before             string     `json:"before"`
	ErrorCode          string     `json:"error_code"`
	GmailSearchPartial bool       `json:"gmail_search_partial,omitempty"`
	MaxMessages        int        `json:"max_messages"`
	ExaminedCount      int        `json:"examined_count"`
	AddedCount         int        `json:"added_count"`
	FolderCount        int        `json:"folder_count"`
	CompletedFolders   int        `json:"completed_folders"`
	CreatedAt          time.Time  `json:"created_at"`
	StartedAt          *time.Time `json:"started_at"`
	FinishedAt         *time.Time `json:"finished_at"`
}

// Lease is the entire durable queue payload; it contains no mailbox data.
type Lease struct {
	RunID   string `json:"run_id"`
	LeaseID string `json:"lease_id"`
}
type PageRequest struct {
	CursorEnvelope secretstore.Envelope `json:"-"`
	Provider       string               `json:"-"`
	Cursor         string               `json:"-"`
	// Mode is private worker input; the manual API never accepts it.
	Mode        string `json:"-"`
	Initialized bool   `json:"-"`
	Folder      string `json:"-"`
	Since       string `json:"-"`
	Before      string `json:"-"`
	UIDValidity uint32 `json:"-"`
	AfterUID    uint32 `json:"-"`
	UpperUID    uint32 `json:"-"`
	Limit       int    `json:"-"`
}
type Page struct {
	GmailSearchPartial bool                 `json:"-"`
	RetryAt            time.Time            `json:"-"`
	CursorEnvelope     secretstore.Envelope `json:"-"`
	RemoteIDs          []string             `json:"-"`
	Cursor             string               `json:"-"`
	Initialized        bool                 `json:"-"`
	UIDValidity        uint32               `json:"-"`
	AfterUID           uint32               `json:"-"`
	UpperUID           uint32               `json:"-"`
	Done               bool                 `json:"-"`
	UIDs               []uint32             `json:"-"`
}
type Work struct {
	Run        Run                            `json:"-"`
	OwnerID    string                         `json:"-"`
	FolderID   string                         `json:"-"`
	Credential mailaccounts.CredentialVersion `json:"-"`
	Page       PageRequest                    `json:"-"`
}
type MessageRef struct {
	RemoteFingerprint string               `json:"-"`
	ID                string               `json:"-"`
	Fingerprint       string               `json:"-"`
	Envelope          secretstore.Envelope `json:"-"`
}
type Scanner interface {
	Discover(context.Context, string, []byte, PageRequest) (Page, error)
}
type ScannerFactory func(context.Context, mailaccounts.CredentialVersion) (Scanner, error)
type Repository interface {
	Request(context.Context, string, string, Input) (Run, error)
	List(context.Context, string, string) ([]Run, error)
	Cancel(context.Context, string, string, string) (Run, error)
	Claim(context.Context) ([]Lease, error)
	Start(context.Context, Lease) (Work, error)
	Finish(context.Context, Lease, Page, []MessageRef, string) error
}
