package ledger

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/llm/llmtest"
)

func acmePayment(accountID uuid.UUID, date string, amountMinor int64) LedgerTransaction {
	return LedgerTransaction{ID: uuid.New(), AccountID: accountID, BookingDate: date, AmountMinor: amountMinor, Currency: "EUR", CounterpartyName: "Acme GmbH"}
}

// laterPayments are n payments of the same merchant after the charge window
// of an order of 2026-11-02.
func laterPayments(accountID uuid.UUID, n int, amountMinor int64) []LedgerTransaction {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	txns := make([]LedgerTransaction, n)
	for i := range txns {
		txns[i] = acmePayment(accountID, start.AddDate(0, 0, i).Format("2006-01-02"), amountMinor)
	}
	return txns
}

func TestAutoLink_FindsAPaymentOlderThanTheNewest500(t *testing.T) {
	e := newEmailScanTest(t, plainMail("bill", "Rechnung"))
	accountID := addAccount(t, e.stores, "Giro")
	payment := acmePayment(accountID, "2026-11-04", -1799)
	tooEarly := acmePayment(accountID, "2026-10-01", -1799)
	commitTransactions(t, e.stores, accountID, append(laterPayments(accountID, 600, -1799), payment, tooEarly)...)

	// the entry side is accepted while the order still fails
	e.answerOrders(llmtest.Error(llm.ErrInvalidOutput))
	e.pushClassification(llmtest.JSON(purchaseClassification()))
	if res := e.scan(t); res.DraftsCreated != 1 || res.OrdersNew != 0 {
		t.Fatalf("first scan = %+v", res)
	}
	purchaseID := e.createPurchase(t)
	if warnings := e.accept(t, e.pending(t)[0], drafts.TargetPurchase, purchaseID.String()); len(warnings) != 0 {
		t.Fatalf("warnings = %q", warnings)
	}

	e.orderFor("Rechnung", 1799)
	if res := e.scan(t); res.OrdersNew != 1 || res.OrdersLinked != 1 {
		t.Fatalf("second scan = %+v", res)
	}
	if got := e.orders(t)[0].LinkedTransactionIDs; !slices.Equal(got, []uuid.UUID{payment.ID}) {
		t.Errorf("linked transactions = %v, want %s", got, payment.ID)
	}
	if got := e.purchaseLinks(t, purchaseID); !slices.Equal(got, []uuid.UUID{payment.ID}) {
		t.Errorf("purchase links = %v, want %s", got, payment.ID)
	}
}

func TestAutoLink_SkipsPaymentsOutsideTheWindowAndLinkedOnes(t *testing.T) {
	e := newEmailScanTest(t, plainMail("first", "Rechnung"))
	e.routeBySubject(map[string]string{"Rechnung": emailRouteOrder})
	e.orderFor("Rechnung", 1799)
	accountID := addAccount(t, e.stores, "Giro")
	payment := acmePayment(accountID, "2026-11-04", -1799)
	commitTransactions(t, e.stores, accountID, append(laterPayments(accountID, 3, -1799), payment, acmePayment(accountID, "2026-11-04", 1799))...)
	if res := e.scan(t); res.OrdersLinked != 1 {
		t.Fatalf("first scan = %+v", res)
	}

	// the only payment in the window belongs to the first order now
	e.imap.addFolder("Orders", plainMail("first", "Rechnung"), plainMail("second", "Rechnung"))
	if res := e.scan(t); res.OrdersNew != 1 || res.OrdersLinked != 0 {
		t.Fatalf("second scan = %+v", res)
	}
}

func TestAutoLink_OrderWithoutADateComparesOnlyTheNewestPayments(t *testing.T) {
	e := newEmailScanTest(t)
	accountID := addAccount(t, e.stores, "Giro")
	old := acmePayment(accountID, "2020-01-01", -1799)
	commitTransactions(t, e.stores, accountID, append(laterPayments(accountID, maxUndatedOrderPayments, -100000), old)...)
	order := LedgerEmailOrder{ID: uuid.New(), Merchant: "Acme GmbH", TotalMinor: 1799, Currency: "EUR"}
	if linked, _, err := e.svc.autoLinkOrder(context.Background(), testUserID, matchRuleForOrder(order), &order); err != nil || linked {
		t.Errorf("linked = %v, err = %v; want no link to a payment of years ago", linked, err)
	}
}
