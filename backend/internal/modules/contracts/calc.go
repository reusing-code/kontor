package contracts

import "time"

const dateFormat = "2006-01-02"

// CancellationDate is the last day on which notice can still arrive for the
// contract to end with the current period; today for a contract that is past
// its minimum duration and does not extend, which can end at any time.
func (c Contract) CancellationDate() *string {
	return c.cancellationDateAt(time.Now().UTC().Truncate(24 * time.Hour))
}

func (c Contract) cancellationDateAt(today time.Time) *string {
	if c.EndDate != "" {
		return nil
	}

	start, err := time.Parse(dateFormat, c.StartDate)
	if err != nil {
		return nil
	}

	// The next period starts on the same day of the month as the contract, so
	// notice has to arrive the day before.
	cancellationFor := func(months int) time.Time {
		return addMonths(addMonths(start, months), -c.NoticePeriodMonths).AddDate(0, 0, -1)
	}

	months := c.MinimumDurationMonths
	cancellation := cancellationFor(months)

	// A negative extension (stored before validation, or restored) would
	// never reach today; it is treated like none.
	if c.ExtensionDurationMonths <= 0 {
		if cancellation.Before(today) {
			return datePtr(today)
		}
		return datePtr(cancellation)
	}

	for cancellation.Before(today) {
		months += c.ExtensionDurationMonths
		cancellation = cancellationFor(months)
	}
	return datePtr(cancellation)
}

// addMonths moves d by whole months and stays in the target month: a day the
// month does not have becomes its last day (AddDate would roll over into the
// next month and give a deadline that is too late).
func addMonths(d time.Time, months int) time.Time {
	first := time.Date(d.Year(), d.Month()+time.Month(months), 1, 0, 0, 0, 0, d.Location())
	lastDay := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d.Day(), lastDay)-1)
}

func (c Contract) IsExpired() bool {
	if c.EndDate == "" {
		return false
	}
	end, err := time.Parse(dateFormat, c.EndDate)
	if err != nil {
		return false
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	return end.Before(today)
}

func datePtr(t time.Time) *string {
	s := t.Format(dateFormat)
	return &s
}
