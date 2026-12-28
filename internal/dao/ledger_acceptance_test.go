package dao

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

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

	admin, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open GORM admin connection: %v", err)
	}
	adminSQLDB, err := admin.DB()
	if err != nil {
		t.Fatalf("get admin sql.DB: %v", err)
	}
	adminSQLDB.SetMaxOpenConns(2)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("generate test schema name: %v", err)
	}
	schemaName := "acceptance_" + hex.EncodeToString(random)
	if err := admin.WithContext(ctx).Exec("CREATE SCHEMA " + schemaName).Error; err != nil {
		_ = adminSQLDB.Close()
		t.Fatalf("create isolated test schema: %v", err)
	}

	parsedURL, err := url.Parse(databaseURL)
	if err != nil {
		_ = adminSQLDB.Close()
		t.Fatalf("parse TEST_DATABASE_URL as URL: %v", err)
	}
	query := parsedURL.Query()
	query.Set("search_path", schemaName)
	parsedURL.RawQuery = query.Encode()
	testDB, err := gorm.Open(postgres.Open(parsedURL.String()), &gorm.Config{
		Logger:         gormlogger.Default.LogMode(gormlogger.Silent),
		TranslateError: true,
	})
	if err != nil {
		_ = adminSQLDB.Close()
		t.Fatalf("open isolated GORM connection: %v", err)
	}
	testSQLDB, err := testDB.DB()
	if err != nil {
		_ = adminSQLDB.Close()
		t.Fatalf("get test sql.DB: %v", err)
	}
	testSQLDB.SetMaxOpenConns(24)
	t.Cleanup(func() {
		_ = testSQLDB.Close()
		cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelCleanup()
		if err := admin.WithContext(cleanupCtx).Exec("DROP SCHEMA " + schemaName + " CASCADE").Error; err != nil {
			t.Errorf("drop isolated test schema: %v", err)
		}
		_ = adminSQLDB.Close()
	})
	database := &Postgres{db: testDB, sqlDB: testSQLDB}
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
	if err := database.db.WithContext(ctx).Raw(`
		INSERT INTO users (id, username, password_hash)
		VALUES (gen_random_uuid(), 'acceptance-' || gen_random_uuid()::text, 'test-hash')
		RETURNING id::text`).Scan(&fixture.userID).Error; err != nil {
		t.Fatalf("insert user fixture: %v", err)
	}
	if err := database.db.WithContext(ctx).Raw(`
		INSERT INTO payment_methods (id, user_id, code, name, aliases, is_default)
		VALUES (gen_random_uuid(), CAST(? AS uuid), 'wechat', '微信', ARRAY['微信支付'], TRUE)
		RETURNING id::text`, fixture.userID).Scan(&fixture.paymentMethodID).Error; err != nil {
		t.Fatalf("insert payment method fixture: %v", err)
	}
	if err := database.db.WithContext(ctx).Raw(`
		INSERT INTO categories (id, user_id, code, name, kind)
		VALUES (gen_random_uuid(), CAST(? AS uuid), 'food', '餐饮', 'expense')
		RETURNING id::text`, fixture.userID).Scan(&fixture.categoryID).Error; err != nil {
		t.Fatalf("insert category fixture: %v", err)
	}
	if err := database.db.WithContext(ctx).Raw(`
		INSERT INTO conversations (id, user_id, title)
		VALUES (gen_random_uuid(), CAST(? AS uuid), 'acceptance')
		RETURNING id::text`, fixture.userID).Scan(&fixture.conversationID).Error; err != nil {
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
	if err := database.db.WithContext(ctx).Raw(`SELECT count(*) FROM ledger_entries WHERE action_id = CAST(? AS uuid)`, actionID).Row().Scan(&count); err != nil {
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
	if err := database.db.WithContext(ctx).Raw(`
		INSERT INTO pending_actions (id, user_id, conversation_id, kind, payload, status, expires_at, created_at, updated_at)
		VALUES (gen_random_uuid(), CAST(? AS uuid), CAST(? AS uuid), 'create_entry', CAST(? AS jsonb), 'pending', ?, ?, ?)
		RETURNING id::text`,
		fixture.userID, fixture.conversationID, string(payload), now.Add(time.Hour), now, now,
	).Row().Scan(&actionID); err != nil {
		t.Fatalf("insert pending action fixture: %v", err)
	}

	if _, err := svc.ConfirmAction(ctx, fixture.userID, actionID); err == nil {
		t.Fatal("ConfirmAction succeeded with a nonexistent category, want insert failure")
	}
	var status string
	var decidedAt *time.Time
	if err := database.db.WithContext(ctx).Raw(`SELECT status, decided_at FROM pending_actions WHERE id = CAST(? AS uuid)`, actionID).Row().Scan(&status, &decidedAt); err != nil {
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
	if err := database.db.WithContext(ctx).Exec(`UPDATE pending_actions SET expires_at = ? WHERE id = CAST(? AS uuid)`, time.Now().UTC().Add(-time.Minute), expiring.ID).Error; err != nil {
		t.Fatalf("expire pending action fixture: %v", err)
	}
	if _, err := svc.ConfirmAction(ctx, fixture.userID, expiring.ID); !errors.Is(err, domain.ErrActionExpired) {
		t.Fatalf("confirm expired action error = %v, want ErrActionExpired", err)
	}
	var status string
	if err := database.db.WithContext(ctx).Raw(`SELECT status FROM pending_actions WHERE id = CAST(? AS uuid)`, expiring.ID).Row().Scan(&status); err != nil {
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
	if err := database.db.WithContext(ctx).Exec(`UPDATE ledger_entries SET note = 'tampered' WHERE id = CAST(? AS uuid)`, confirmation.Entry.ID).Error; err == nil {
		t.Fatal("UPDATE ledger entry succeeded, want append-only rejection")
	}
	if err := database.db.WithContext(ctx).Exec(`DELETE FROM ledger_entries WHERE id = CAST(? AS uuid)`, confirmation.Entry.ID).Error; err == nil {
		t.Fatal("DELETE ledger entry succeeded, want append-only rejection")
	}
	var note string
	if err := database.db.WithContext(ctx).Raw(`SELECT note FROM ledger_entries WHERE id = CAST(? AS uuid)`, confirmation.Entry.ID).Row().Scan(&note); err != nil {
		t.Fatalf("read posted entry: %v", err)
	}
	if note != confirmation.Entry.Note {
		t.Fatalf("note after rejected mutations = %q, want %q", note, confirmation.Entry.Note)
	}
	if _, err := svc.CancelAction(ctx, fixture.userID, action.ID); !errors.Is(err, domain.ErrActionNotCancellable) {
		t.Fatalf("cancel confirmed action error = %v, want ErrActionNotCancellable", err)
	}
}
