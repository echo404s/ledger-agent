package dao

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/domain"
	"github.com/echo404/ledger-agent/internal/service"
)

type ledgerFixture struct {
	userID          string
	conversationID  string
	categoryID      string
	paymentMethodID string
}

func openAcceptanceDB(t *testing.T) (*Postgres, context.Context) {
	t.Helper()
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL acceptance test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	adminConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	adminConfig.MaxConns = 2
	admin, err := pgxpool.NewWithConfig(ctx, adminConfig)
	if err != nil {
		t.Fatalf("open PostgreSQL admin pool: %v", err)
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("generate test schema name: %v", err)
	}
	schemaName := "acceptance_" + hex.EncodeToString(random)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schemaName}.Sanitize()); err != nil {
		admin.Close()
		t.Fatalf("create isolated test schema: %v", err)
	}

	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		admin.Close()
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	config.MaxConns = 24
	config.ConnConfig.RuntimeParams["search_path"] = schemaName
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		admin.Close()
		t.Fatalf("open PostgreSQL pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelCleanup()
		if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA "+pgx.Identifier{schemaName}.Sanitize()+" CASCADE"); err != nil {
			t.Errorf("drop isolated test schema: %v", err)
		}
		admin.Close()
	})
	database := &Postgres{pool: pool}
	version, err := database.Migrate(ctx)
	if err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	if version < 2 {
		t.Fatalf("schema version = %d, want at least 2", version)
	}
	return database, ctx
}

func newLedgerService(t *testing.T, database *Postgres) *service.LedgerService {
	t.Helper()
	clock, err := biztime.New("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load test clock: %v", err)
	}
	return service.NewLedgerService(database, clock, 24*time.Hour)
}

func seedLedgerFixture(t *testing.T, database *Postgres, ctx context.Context) ledgerFixture {
	t.Helper()
	var fixture ledgerFixture
	if err := database.pool.QueryRow(ctx, `
		INSERT INTO users (id, username, password_hash)
		VALUES (gen_random_uuid(), 'acceptance-' || gen_random_uuid()::text, 'test-hash')
		RETURNING id::text`).Scan(&fixture.userID); err != nil {
		t.Fatalf("insert user fixture: %v", err)
	}
	if err := database.pool.QueryRow(ctx, `
		INSERT INTO payment_methods (id, user_id, code, name, aliases, is_default)
		VALUES (gen_random_uuid(), $1::uuid, 'wechat', '微信', ARRAY['微信支付'], TRUE)
		RETURNING id::text`, fixture.userID).Scan(&fixture.paymentMethodID); err != nil {
		t.Fatalf("insert payment method fixture: %v", err)
	}
	if err := database.pool.QueryRow(ctx, `
		INSERT INTO categories (id, user_id, code, name, kind)
		VALUES (gen_random_uuid(), $1::uuid, 'food', '餐饮', 'expense')
		RETURNING id::text`, fixture.userID).Scan(&fixture.categoryID); err != nil {
		t.Fatalf("insert category fixture: %v", err)
	}
	if err := database.pool.QueryRow(ctx, `
		INSERT INTO conversations (id, user_id, title)
		VALUES (gen_random_uuid(), $1::uuid, 'acceptance')
		RETURNING id::text`, fixture.userID).Scan(&fixture.conversationID); err != nil {
		t.Fatalf("insert conversation fixture: %v", err)
	}
	return fixture
}

func createManualExpense(t *testing.T, svc *service.LedgerService, ctx context.Context, fixture ledgerFixture, amount string) domain.PendingAction {
	t.Helper()
	action, err := svc.CreateManualEntry(ctx, service.CreateManualEntryInput{
		UserID:          fixture.userID,
		ConversationID:  fixture.conversationID,
		EntryType:       string(domain.EntryExpense),
		Amount:          amount,
		CategoryID:      fixture.categoryID,
		PaymentMethodID: fixture.paymentMethodID,
		Note:            "午饭牛肉面",
	})
	if err != nil {
		t.Fatalf("CreateManualEntry: %v", err)
	}
	if action.Status != domain.ActionPending {
		t.Fatalf("new action status = %s, want pending", action.Status)
	}
	return action
}

func countEntriesForAction(t *testing.T, database *Postgres, ctx context.Context, actionID string) int {
	t.Helper()
	var count int
	if err := database.pool.QueryRow(ctx, `SELECT count(*) FROM ledger_entries WHERE action_id = $1::uuid`, actionID).Scan(&count); err != nil {
		t.Fatalf("count ledger entries: %v", err)
	}
	return count
}

func TestConcurrentConfirmCreatesSingleEntry(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	action := createManualExpense(t, svc, ctx, fixture, "28.50")

	const workers = 20
	start := make(chan struct{})
	results := make(chan domain.Confirmation, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			confirmation, err := svc.ConfirmAction(ctx, fixture.userID, action.ID)
			if err != nil {
				errs <- err
				return
			}
			results <- confirmation
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Errorf("concurrent ConfirmAction: %v", err)
	}
	entryIDs := make(map[string]struct{})
	var entryID string
	for result := range results {
		entryID = result.Entry.ID
		entryIDs[result.Entry.ID] = struct{}{}
		if result.Action.Status != domain.ActionConfirmed {
			t.Errorf("confirmed action status = %s", result.Action.Status)
		}
		if result.Entry.AmountMinor != -2850 || result.Entry.EntryType != domain.EntryExpense {
			t.Errorf("posted entry = type %s amount %d, want expense -2850", result.Entry.EntryType, result.Entry.AmountMinor)
		}
	}
	if len(entryIDs) != 1 {
		t.Fatalf("unique entry IDs = %d, want 1", len(entryIDs))
	}
	if count := countEntriesForAction(t, database, ctx, action.ID); count != 1 {
		t.Fatalf("ledger rows for action = %d, want 1", count)
	}

	repeated, err := svc.ConfirmAction(ctx, fixture.userID, action.ID)
	if err != nil {
		t.Fatalf("repeated ConfirmAction: %v", err)
	}
	if repeated.Entry.ID != entryID {
		t.Fatal("repeated confirmation returned a different ledger entry")
	}
	if count := countEntriesForAction(t, database, ctx, action.ID); count != 1 {
		t.Fatalf("ledger rows after repeated confirm = %d, want 1", count)
	}
}

func TestConfirmRollbackLeavesNoPartialState(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	now := time.Now().UTC()
	invalidDraft := domain.EntryDraft{
		EntryType:       domain.EntryExpense,
		AmountMinor:     100,
		Currency:        "CNY",
		CategoryID:      "00000000-0000-0000-0000-000000000000",
		PaymentMethodID: fixture.paymentMethodID,
		OccurredAt:      now,
		Note:            "must roll back",
	}
	payload, err := json.Marshal(invalidDraft)
	if err != nil {
		t.Fatalf("marshal invalid draft: %v", err)
	}
	var actionID string
	if err := database.pool.QueryRow(ctx, `
		INSERT INTO pending_actions (id, user_id, conversation_id, kind, payload, status, expires_at, created_at, updated_at)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'create_entry', $3::jsonb, 'pending', $4, $5, $5)
		RETURNING id::text`,
		fixture.userID, fixture.conversationID, string(payload), now.Add(time.Hour), now,
	).Scan(&actionID); err != nil {
		t.Fatalf("insert pending action fixture: %v", err)
	}

	if _, err := svc.ConfirmAction(ctx, fixture.userID, actionID); err == nil {
		t.Fatal("ConfirmAction succeeded with a nonexistent category, want insert failure")
	}
	var status string
	var decidedAt *time.Time
	if err := database.pool.QueryRow(ctx, `SELECT status, decided_at FROM pending_actions WHERE id = $1::uuid`, actionID).Scan(&status, &decidedAt); err != nil {
		t.Fatalf("read action after failed confirm: %v", err)
	}
	if status != string(domain.ActionPending) || decidedAt != nil {
		t.Fatalf("after failed confirm status=%q decided_at=%v, want pending with no decided_at", status, decidedAt)
	}
	if count := countEntriesForAction(t, database, ctx, actionID); count != 0 {
		t.Fatalf("ledger rows after failed confirm = %d, want 0", count)
	}
	if _, err := svc.CancelAction(ctx, fixture.userID, actionID); err != nil {
		t.Fatalf("cancel failed fixture action: %v", err)
	}
}

func TestActionStateMachine(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	action := createManualExpense(t, svc, ctx, fixture, "10.00")

	cancelled, err := svc.CancelAction(ctx, fixture.userID, action.ID)
	if err != nil || cancelled.Status != domain.ActionCancelled {
		t.Fatalf("first cancel = (%+v, %v), want cancelled", cancelled.Status, err)
	}
	repeated, err := svc.CancelAction(ctx, fixture.userID, action.ID)
	if err != nil || repeated.Status != domain.ActionCancelled {
		t.Fatalf("repeated cancel = (%+v, %v), want idempotent cancelled", repeated.Status, err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, action.ID); !errors.Is(err, domain.ErrActionNotConfirmable) {
		t.Fatalf("confirm cancelled action error = %v, want ErrActionNotConfirmable", err)
	}
	if count := countEntriesForAction(t, database, ctx, action.ID); count != 0 {
		t.Fatalf("ledger rows after cancelled confirm = %d, want 0", count)
	}

	expiring := createManualExpense(t, svc, ctx, fixture, "12.00")
	if _, err := database.pool.Exec(ctx, `UPDATE pending_actions SET expires_at = $2 WHERE id = $1::uuid`, expiring.ID, time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatalf("expire pending action fixture: %v", err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, expiring.ID); !errors.Is(err, domain.ErrActionExpired) {
		t.Fatalf("confirm expired action error = %v, want ErrActionExpired", err)
	}
	var status string
	if err := database.pool.QueryRow(ctx, `SELECT status FROM pending_actions WHERE id = $1::uuid`, expiring.ID).Scan(&status); err != nil {
		t.Fatalf("read expired action: %v", err)
	}
	if status != string(domain.ActionExpired) {
		t.Fatalf("expired action status = %q, want expired", status)
	}
	if count := countEntriesForAction(t, database, ctx, expiring.ID); count != 0 {
		t.Fatalf("ledger rows for expired action = %d, want 0", count)
	}
}

func TestPostedLedgerEntryCannotBeMutated(t *testing.T) {
	database, ctx := openAcceptanceDB(t)
	svc := newLedgerService(t, database)
	fixture := seedLedgerFixture(t, database, ctx)
	action := createManualExpense(t, svc, ctx, fixture, "8.88")
	confirmation, err := svc.ConfirmAction(ctx, fixture.userID, action.ID)
	if err != nil {
		t.Fatalf("ConfirmAction: %v", err)
	}
	if _, err := database.pool.Exec(ctx, `UPDATE ledger_entries SET note = 'tampered' WHERE id = $1::uuid`, confirmation.Entry.ID); err == nil {
		t.Fatal("UPDATE ledger entry succeeded, want append-only rejection")
	}
	if _, err := database.pool.Exec(ctx, `DELETE FROM ledger_entries WHERE id = $1::uuid`, confirmation.Entry.ID); err == nil {
		t.Fatal("DELETE ledger entry succeeded, want append-only rejection")
	}
	var note string
	if err := database.pool.QueryRow(ctx, `SELECT note FROM ledger_entries WHERE id = $1::uuid`, confirmation.Entry.ID).Scan(&note); err != nil {
		t.Fatalf("read posted entry: %v", err)
	}
	if note != confirmation.Entry.Note {
		t.Fatalf("note after rejected mutations = %q, want %q", note, confirmation.Entry.Note)
	}
	if _, err := svc.CancelAction(ctx, fixture.userID, action.ID); !errors.Is(err, domain.ErrActionNotCancellable) {
		t.Fatalf("cancel confirmed action error = %v, want ErrActionNotCancellable", err)
	}
}
