package contracts

import (
	"testing"
	"time"
)

func today() string {
	return time.Now().UTC().Truncate(24 * time.Hour).Format(dateFormat)
}

func monthsAgo(n int) string {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, -n, 0).Format(dateFormat)
}

func monthsFromNow(n int) string {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, n, 0).Format(dateFormat)
}

func TestCancellationDate_WithEndDate_ReturnsNil(t *testing.T) {
	c := Contract{StartDate: "2024-01-01", EndDate: "2025-12-31"}
	if c.CancellationDate() != nil {
		t.Error("expected nil for contract with endDate")
	}
}

func TestCancellationDateAt(t *testing.T) {
	tests := []struct {
		name                       string
		today, start               string
		minimum, notice, extension int
		want                       string
	}{
		{"no extension", "2026-06-15", "2025-12-15", 12, 3, 0, "2026-09-14"},
		{"no extension, deadline passed: today", "2026-06-15", "2024-06-15", 12, 3, 0, "2026-06-15"},
		{"extension, minimum still running", "2026-06-15", "2025-12-15", 24, 3, 12, "2027-09-14"},
		{"extension, minimum over", "2026-06-15", "2023-12-15", 12, 3, 12, "2026-09-14"},
		{"extension, notice of this period passed", "2026-06-15", "2024-08-15", 12, 3, 12, "2027-05-14"},
		{"deadline is today", "2026-06-15", "2025-09-16", 12, 3, 12, "2026-06-15"},
		{"deadline was yesterday", "2026-06-15", "2025-09-15", 12, 3, 12, "2027-06-14"},
		{"calendar year, three months notice", "2026-06-15", "2026-01-01", 12, 3, 12, "2026-09-30"},
		{"calendar year, no notice period", "2026-06-15", "2026-01-01", 12, 0, 12, "2026-12-31"},
		{"period ends with February", "2026-06-15", "2026-03-01", 12, 1, 12, "2027-01-31"},
		{"notice longer than the extension", "2026-06-15", "2025-01-10", 12, 3, 1, "2026-07-09"},

		{"notice ends in a shorter month", "2026-12-31", "2026-08-31", 12, 2, 0, "2027-06-29"},
		{"notice ends in February", "2026-12-31", "2026-03-31", 12, 1, 0, "2027-02-27"},
		{"notice ends in February of a leap year", "2027-12-31", "2027-03-31", 12, 1, 0, "2028-02-28"},
		{"start on 29 February", "2026-06-15", "2024-02-29", 12, 1, 12, "2027-01-27"},
		{"monthly extensions keep the day of the start", "2026-03-05", "2026-01-31", 1, 0, 1, "2026-03-30"},
		{"across the turn of the year", "2026-12-31", "2026-01-31", 12, 2, 12, "2027-11-29"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			today, err := time.Parse(dateFormat, tt.today)
			if err != nil {
				t.Fatal(err)
			}
			c := Contract{
				StartDate:               tt.start,
				MinimumDurationMonths:   tt.minimum,
				NoticePeriodMonths:      tt.notice,
				ExtensionDurationMonths: tt.extension,
			}
			got := c.cancellationDateAt(today)
			if got == nil {
				t.Fatal("expected a cancellation date")
			}
			if *got != tt.want {
				t.Errorf("got %s, want %s", *got, tt.want)
			}
		})
	}
}

func TestCancellationDate_InvalidStartDate(t *testing.T) {
	c := Contract{StartDate: "not-a-date"}
	if c.CancellationDate() != nil {
		t.Error("expected nil for invalid start date")
	}
}

func TestIsExpired_NoEndDate(t *testing.T) {
	c := Contract{StartDate: "2024-01-01"}
	if c.IsExpired() {
		t.Error("contract without endDate should not be expired")
	}
}

func TestIsExpired_FutureEndDate(t *testing.T) {
	c := Contract{StartDate: "2024-01-01", EndDate: monthsFromNow(6)}
	if c.IsExpired() {
		t.Error("contract with future endDate should not be expired")
	}
}

func TestIsExpired_PastEndDate(t *testing.T) {
	c := Contract{StartDate: "2024-01-01", EndDate: monthsAgo(1)}
	if !c.IsExpired() {
		t.Error("contract with past endDate should be expired")
	}
}

func TestIsExpired_InvalidEndDate(t *testing.T) {
	c := Contract{StartDate: "2024-01-01", EndDate: "bad"}
	if c.IsExpired() {
		t.Error("contract with invalid endDate should not be expired")
	}
}

func TestCancellationDate_NegativeExtensionTerminates(t *testing.T) {
	c := Contract{StartDate: monthsAgo(24), MinimumDurationMonths: 12, ExtensionDurationMonths: -1, NoticePeriodMonths: 1}
	done := make(chan *string, 1)
	go func() { done <- c.CancellationDate() }()
	select {
	case got := <-done:
		if got == nil || *got != today() {
			t.Errorf("CancellationDate = %v, want today (treated like no extension)", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CancellationDate did not return for a negative extension")
	}
}
