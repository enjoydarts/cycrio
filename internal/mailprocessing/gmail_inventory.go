package mailprocessing

import "context"

// GmailRetentionInventory describes records linked to a Gmail account by
// retained identifiers. The counts do not establish provenance per field.
type GmailRetentionInventory struct {
	Records              map[string]int64 `json:"records"`
	MixedSourceContracts int64            `json:"mixed_source_contracts"`
	Unresolved           []string         `json:"unresolved"`
}

type GmailInventoryRepository interface {
	GmailRetentionInventory(context.Context, string, string) (GmailRetentionInventory, error)
}

func (s *Service) GmailRetentionInventory(ctx context.Context, owner, account string) (GmailRetentionInventory, error) {
	if !ValidID(owner) || !ValidID(account) {
		return GmailRetentionInventory{}, ErrInvalid
	}
	repo, ok := s.repo.(GmailInventoryRepository)
	if !ok {
		return GmailRetentionInventory{}, ErrUnavailable
	}
	inventory, err := repo.GmailRetentionInventory(ctx, owner, account)
	return inventory, safe(err)
}
