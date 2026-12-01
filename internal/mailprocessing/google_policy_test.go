package mailprocessing

import (
	"context"
	"testing"

	"github.com/enjoydarts/cycrio/internal/ai"
	"github.com/enjoydarts/cycrio/internal/mailaccounts"
	"github.com/enjoydarts/cycrio/internal/mailcontent"
	"github.com/enjoydarts/cycrio/internal/mailsync"
)

func TestGmailAnalysisRequiresVerifiedSendingProfile(t *testing.T) {
	for _, provider := range []string{"liquid", "typesafe"} {
		t.Run(provider, func(t *testing.T) {
			r, keys, lease := pipelineFixture(t)
			r.w.Credential.Provider = "gmail"
			r.w.Profile.Primary.Provider = provider
			r.w.Profile.Primary.ModelID = "jev-1.14.0"
			var err error
			r.w.Envelope, err = keys.Seal([]byte(`{"Provider":"gmail","RemoteID":"synthetic-id"}`), mailsync.MessageAAD(mailsync.Work{OwnerID: r.w.OwnerID, FolderID: r.w.FolderID, Run: mailsync.Run{AccountID: r.w.Run.AccountID}}, r.w.MessageID))
			if err != nil {
				t.Fatal(err)
			}
			s := NewService(r, keys, nil, inference(func(context.Context, ai.Request) (ai.Response, error) {
				t.Fatal("mail was sent with an unverified profile")
				return ai.Response{}, nil
			}), func(context.Context, string) ([]byte, error) { return []byte("synthetic-key"), nil }, WithReaderFactory(func(context.Context, mailaccounts.CredentialVersion) (mailcontent.Reader, error) {
				return textReader(func(context.Context, string, []byte, mailcontent.Source) ([]byte, error) {
					return []byte("synthetic mail"), nil
				}), nil
			}))
			if err = s.Execute(context.Background(), lease); err != nil {
				t.Fatal(err)
			}
			if r.completion.ErrorCode != "gmail_ai_eligibility_required" || r.calls != 0 {
				t.Fatal(r.completion, r.calls)
			}
		})
	}
}
