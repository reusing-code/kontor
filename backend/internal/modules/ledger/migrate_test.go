package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/storage/migration"
)

func allKeys(t *testing.T, db *badger.DB) []string {
	t.Helper()
	var keys []string
	if err := db.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			keys = append(keys, string(it.Item().Key()))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return keys
}

func setRaw(t *testing.T, db *badger.DB, key, value string) {
	t.Helper()
	if err := db.Update(func(txn *badger.Txn) error { return txn.Set([]byte(key), []byte(value)) }); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateEmailSingleFolder_DropsTheDraftsFolderAndItsKeys(t *testing.T) {
	db := newTestStore(t).e.DB()
	user, other := uuid.NewString(), uuid.NewString()
	acc, otherAcc := uuid.New(), uuid.New()
	ledger := func(userID, rest string) string { return fmt.Sprintf("u/%s/mod/ledger/%s", userID, rest) }

	record := fmt.Sprintf(`{"id":%q,"name":"Mailbox","imapHost":"h","imapPort":993,"username":"u","encryptedPassword":"x","useTls":true,`+
		`"folder":"Orders","draftsFolder":"Kontor","processedAction":"move","processedFolder":"Done",`+
		`"draftsProcessedAction":"delete","draftsProcessedFolder":"","preClassify":true,"scanSince":"2026-01-01",`+
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}`, acc)
	setRaw(t, db, ledger(user, "emailacc/"+acc.String()), record)
	otherRecord := fmt.Sprintf(`{"id":%q,"name":"Other","folder":"INBOX","security":"tls","scanSince":"2026-01-01"}`, otherAcc)
	setRaw(t, db, ledger(other, "emailacc/"+otherAcc.String()), otherRecord)

	dropped := []string{
		ledger(user, "idx/epend/"+acc.String()+"/d/<a@example.org>"),
		ledger(user, "idx/epend/"+acc.String()+"/d/uid:1"),
		ledger(user, "idx/dseen/"+acc.String()+"/uid:7"),
		ledger(user, "idx/erej/"+acc.String()+"/drafts/uid:3"),
		ledger(user, "idx/erej/"+acc.String()+"/drafts/<b@example.org>"),
		ledger(other, "idx/dseen/"+otherAcc.String()+"/uid:7"),
	}
	contractID, costID := uuid.NewString(), uuid.NewString()
	goneAcc := uuid.New()
	kept := []string{
		ledger(user, "idx/epend/"+acc.String()+"/o/<c@example.org>"),
		ledger(user, "idx/dseen/"+acc.String()+"/<a@example.org>"),
		ledger(user, "idx/erej/"+acc.String()+"/uid:4"),
		ledger(user, "idx/eseen/"+acc.String()+"/uid:9"),
		ledger(user, "edmsg/"+acc.String()+"/<d@example.org>"),
		ledger(user, "elink/contract/"+contractID+"/"+acc.String()+"/<a@example.org>"),
		ledger(user, "elink/cost/"+costID+"/"+acc.String()+"/<a/b@example.org>"),
		ledger(user, "elink/purchase/"+uuid.NewString()+"/"+goneAcc.String()+"/<c@example.org>"),
		ledger(other, "idx/dseen/"+otherAcc.String()+"/<a@example.org>"),
		ledger(other, "idx/epend/"+acc.String()+"/d/<x@example.org>"),
		fmt.Sprintf("u/%s/mod/contracts/con/%s", user, uuid.NewString()),
		fmt.Sprintf("u/%s/drafts/src/email/%s:<d@example.org>", user, acc),
	}
	for _, key := range append(slices.Clone(dropped), kept...) {
		setRaw(t, db, key, `{"reason":"x"}`)
	}

	for run := range 2 {
		if err := migrateEmailSingleFolder(db); err != nil {
			t.Fatalf("run %d: %v", run+1, err)
		}
	}

	keys := allKeys(t, db)
	// the email links of existing accounts get their index entry
	backfilled := []string{
		ledger(user, "idx/elink_msg/"+acc.String()+"/<a@example.org>/contract/"+contractID),
		ledger(user, "idx/elink_msg/"+acc.String()+"/<a/b@example.org>/cost/"+costID),
	}
	for _, key := range backfilled {
		if !slices.Contains(keys, key) {
			t.Errorf("%s was not written", key)
		}
	}
	if n := len(slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return !strings.Contains(k, "/idx/elink_msg/") })); n != len(backfilled) {
		t.Errorf("%d index entries, want %d (none for a deleted account)", n, len(backfilled))
	}
	var entities []ledgerEmailLinkedEntity
	if err := db.View(func(txn *badger.Txn) error {
		var err error
		entities, err = emailLinkedEntities(txn, user, acc, "<a/b@example.org>")
		return err
	}); err != nil || len(entities) != 1 || entities[0] != (ledgerEmailLinkedEntity{EntityType: "cost", EntityID: costID}) {
		t.Errorf("entities = %+v, %v", entities, err)
	}
	for _, key := range dropped {
		if slices.Contains(keys, key) {
			t.Errorf("%s survived", key)
		}
	}
	for _, key := range kept {
		if !slices.Contains(keys, key) {
			t.Errorf("%s was deleted", key)
		}
	}
	var got map[string]json.RawMessage
	if err := db.View(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(ledger(user, "emailacc/"+acc.String())))
		if err != nil {
			return err
		}
		return item.Value(func(val []byte) error { return json.Unmarshal(val, &got) })
	}); err != nil {
		t.Fatal(err)
	}
	for _, field := range removedEmailAccountFields {
		if _, ok := got[field]; ok {
			t.Errorf("%s survived: %v", field, got)
		}
	}
	for field, want := range map[string]string{"folder": `"Orders"`, "processedAction": `"move"`, "processedFolder": `"Done"`, "useTls": "true", "encryptedPassword": `"x"`} {
		if string(got[field]) != want {
			t.Errorf("%s = %s, want %s", field, got[field], want)
		}
	}
	// a record without the fields is left byte for byte
	var otherGot string
	if err := db.View(func(txn *badger.Txn) error {
		item, err := txn.Get([]byte(ledger(other, "emailacc/"+otherAcc.String())))
		if err != nil {
			return err
		}
		return item.Value(func(val []byte) error { otherGot = string(val); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	if otherGot != otherRecord {
		t.Errorf("untouched record = %s", otherGot)
	}
}

func TestMigrateEmailSingleFolder_RunsAsLedgerMigrationOne(t *testing.T) {
	db := newTestStore(t).e.DB()
	m := &Module{}
	if head := migration.Head(m.Migrations()); head != 1 {
		t.Fatalf("head = %d, want 1", head)
	}
	if err := migration.RunModule(db, slog.New(slog.DiscardHandler), ModuleID, m.Migrations()); err != nil {
		t.Fatal(err)
	}
	if keys := allKeys(t, db); !slices.Equal(keys, []string{"_meta/schema/ledger"}) {
		t.Errorf("keys = %v", keys)
	}
}

// After the migration, the scan treats messages of the former drafts folder
// that the user moved into the remaining folder by what is known of them.
func TestMigrateEmailSingleFolder_MovedMessages(t *testing.T) {
	env := newEmailScanTest(t, plainMail("decided", "Laptop"), plainMail("early", "Vertrag"), plainMail("late", "Vertrag"))
	env.setAction(t, EmailActionMove)
	env.orderFor("Laptop", 129900)
	ctx := context.Background()
	db := env.store.e.DB()
	draftsFolderRef := emailMailboxRef{UID: 42, UIDValidity: 7}

	// as left by the drafts folder: a decided draft whose entity is linked
	// to the email (elink and dseen, no idx/elink_msg yet), and two pending
	// drafts
	purchaseID := env.createPurchase(t)
	setRaw(t, db, fmt.Sprintf("u/%s/mod/ledger/elink/purchase/%s/%s/<decided@example.org>", testUserID, purchaseID, env.account.ID),
		fmt.Sprintf(`{"entityType":"purchase","entityId":%q,"emailAccountId":%q,"accountName":"Mailbox","messageId":"<decided@example.org>","createdAt":"2026-11-01T00:00:00Z"}`, purchaseID, env.account.ID))
	setRaw(t, db, fmt.Sprintf("u/%s/mod/ledger/idx/dseen/%s/<decided@example.org>", testUserID, env.account.ID), `{"reason":"accepted","at":"2026-11-01T00:00:00Z"}`)
	pending := map[string]drafts.Draft{}
	for _, id := range []string{"early", "late"} {
		key := "<" + id + "@example.org>"
		if err := env.store.putLedgerEmailDraftMessage(t.Context(), testUserID, env.account.ID, key, ledgerEmailDraftMessage{MessageID: key, emailMailboxRef: draftsFolderRef}); err != nil {
			t.Fatal(err)
		}
		d, err := drafts.New(drafts.Source{Kind: drafts.SourceEmail, Ref: emailDraftRef(env.account.ID, key), Title: id}, drafts.TargetNone, "", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := env.drafts.Create(ctx, testUserID, d); err != nil {
			t.Fatal(err)
		}
		pending[id] = d
	}
	setRaw(t, db, fmt.Sprintf("u/%s/mod/ledger/idx/epend/%s/d/<early@example.org>", testUserID, env.account.ID), `{"uid":42,"uidValidity":7}`)
	setRaw(t, db, fmt.Sprintf("u/%s/mod/ledger/idx/dseen/%s/uid:3", testUserID, env.account.ID), `{"reason":"unreadable"}`)
	if err := migrateEmailSingleFolder(db); err != nil {
		t.Fatal(err)
	}
	if got := env.pendingActions(t); len(got) != 0 {
		t.Fatalf("pending actions after the migration = %+v", got)
	}

	// decided before the scan saw it: nothing is moved before its order side ran
	env.reject(t, pending["early"])
	env.waitForActions()
	if got := env.pendingActions(t); len(got) != 0 {
		t.Fatalf("queued before the order side ran: %+v", got)
	}

	accountID := addAccount(t, env.stores, "Card")
	txnID := env.transaction(t, accountID, -129900)
	res := env.scan(t)
	// the order sides run for the first time; no entry side runs again
	if res.OrdersLinked != 1 || res.DraftsCreated != 0 || env.calls(operationEmailDraft) != 0 {
		t.Fatalf("scan = %+v, classifier calls = %d", res, env.calls(operationEmailDraft))
	}
	if refs := env.references(t, txnID); !slices.Contains(refs, LedgerTransactionReference{Type: EmailLinkPurchase, TargetID: purchaseID}) {
		t.Errorf("the auto-linked order did not link the purchase created from the email: %+v", refs)
	}
	// decided and finished messages were moved by the scan, the pending draft keeps its message
	if got := env.imap.uids("Orders"); !slices.Equal(got, []uint32{3}) {
		t.Fatalf("Orders = %v, want only the message with the pending draft (uid 3)", got)
	}

	// the pending draft can still be accepted; its action is queued for the folder
	env.accept(t, pending["late"], drafts.TargetContract, env.createContract(t).String())
	env.waitForActions()
	assertFolder(t, env.imap, "Orders", 0)
	assertFolder(t, env.imap, "Done", 3)
}

func TestImportSection_FormerDraftsFolderIsAWarning(t *testing.T) {
	section := func(accounts ...string) []byte {
		return []byte(`{"schemaVersion":0,"accounts":[],"categories":[],"imports":[],"transactions":[],` +
			`"emailAccounts":[` + strings.Join(accounts, ",") + `],"emailOrders":[]}`)
	}
	account := func(name, fields string) string {
		return `{"id":"` + uuid.NewString() + `","name":"` + name + `","imapHost":"h","imapPort":993,"username":"u","security":"tls","folder":"Orders",` + fields + `}`
	}
	ctx := context.Background()
	dst := newTestStore(t)
	m := &Module{store: dst.Store}
	res := module.NewImportResult()
	if err := m.ImportSection(ctx, "u1", section(
		account("with", `"folder":" Orders ","draftsFolder":"Kontor","draftsProcessedAction":"move","draftsProcessedFolder":"Orders","preClassify":true,"processedAction":"move","processedFolder":"Kontor"`),
		account("without", `"draftsFolder":"","preClassify":false`),
		`{"id":"`+uuid.NewString()+`","name":"old","imapHost":"h","imapPort":993,"username":"u","draftsFolder":" Kontor "}`,
	), res); err != nil {
		t.Fatalf("ImportSection: %v", err)
	}
	var warned []string
	for _, w := range res.Warnings {
		if strings.Contains(w, "Kontor inbox folder") {
			warned = append(warned, w)
		}
	}
	want := []string{
		`ledger: email account "with" had the Kontor inbox folder "Kontor", which is no longer scanned; move its messages into the folder "Orders"`,
		// an old export without a folder names none
		`ledger: email account "old" had the Kontor inbox folder "Kontor", which is no longer scanned`,
	}
	if !slices.Equal(warned, want) {
		t.Fatalf("warnings = %q", res.Warnings)
	}

	// the export of the imported accounts has none of the removed fields
	data, err := m.ExportSection(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range removedEmailAccountFields {
		if strings.Contains(string(data), `"`+field+`"`) {
			t.Errorf("export has %s: %s", field, data)
		}
	}
	imported, err := dst.ListLedgerEmailAccounts(ctx, "u1")
	if err != nil || len(imported) != 3 {
		t.Fatalf("imported = %+v, %v", imported, err)
	}
	for _, a := range imported {
		if a.Name == "with" && (a.ProcessedAction != EmailActionMove || a.ProcessedFolder != "Kontor") {
			t.Errorf("action = %q, %q", a.ProcessedAction, a.ProcessedFolder)
		}
	}
}

func TestImportSection_RefusesAnInvalidMoveTarget(t *testing.T) {
	ctx := context.Background()
	dst := newTestStore(t)
	for name, fields := range map[string]string{
		"target is the folder": `"folder":"Orders","processedAction":"move","processedFolder":" Orders "`,
		"move without target":  `"folder":"Orders","processedAction":"move"`,
		"unknown action":       `"folder":"Orders","processedAction":"archive"`,
		"overlong folder":      `"folder":"` + strings.Repeat("x", maxEmailFolderRunes+1) + `"`,
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(`{"schemaVersion":0,"accounts":[{"id":"` + uuid.NewString() + `","name":"Main","bank":"DKB","currency":"EUR"}],"categories":[],"imports":[],"transactions":[],` +
				`"emailAccounts":[{"id":"` + uuid.NewString() + `","name":"M","imapHost":"h","imapPort":993,"username":"u",` + fields + `}],"emailOrders":[]}`)
			err := (&Module{store: dst.Store}).ImportSection(ctx, "u2", data, module.NewImportResult())
			if !errors.Is(err, module.ErrInvalidSection) {
				t.Fatalf("err = %v, want ErrInvalidSection", err)
			}
			if empty, err := (&Module{store: dst.Store}).IsEmpty(ctx, "u2"); err != nil || !empty {
				t.Errorf("something was written: empty = %v, %v", empty, err)
			}
		})
	}
}
