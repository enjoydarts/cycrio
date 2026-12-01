package database

// A Gmail connection must be verified again before its evidence can be used
// for new decisions. Historical reads remain available independently.
const unavailableGmailSource = `source_account.provider='gmail' AND (source_account.state<>'ready' OR NOT EXISTS(SELECT 1 ` + currentGmailMCPBinding + `))`

// Both columns are fixed SQL expressions from the caller. A linked source
// shows that an automatic action may depend on Gmail, even when a newer input
// comes from another connection. A contract with manual values only has no link.
func hasUnavailableGmailContractSource(ownerColumn, contractColumn string) string {
	return `EXISTS(SELECT 1 FROM subscription_sources linked
 JOIN mail_processing_items item ON item.owner_id=linked.owner_id AND item.id=linked.result_id
 JOIN mail_accounts source_account ON source_account.owner_id=item.owner_id AND source_account.id=item.account_id
 WHERE linked.owner_id=` + ownerColumn + ` AND linked.subscription_id=` + contractColumn + ` AND ` + unavailableGmailSource + `)`
}
