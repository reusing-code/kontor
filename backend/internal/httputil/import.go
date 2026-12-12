package httputil

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
)

// MaxItemImportBytes caps the whole multipart request of an item import
// (contracts, purchases, vehicle costs).
const MaxItemImportBytes = 10 << 20

// ImportResult is the response of an item import: the number of created
// rows and one error per skipped row.
type ImportResult struct {
	Created int              `json:"created"`
	Errors  []ImportRowError `json:"errors"`
}

// ImportRowError reports a skipped row; Row is 1-based.
type ImportRowError struct {
	Row   int    `json:"row"`
	Error string `json:"error"`
}

// ReadImportRows reads the multipart field "file" of an item import as a
// JSON array of T, with the request capped at MaxItemImportBytes. On
// failure it has answered the request: 413 for a request over the cap, 400
// for a broken form, a missing file or invalid JSON.
func ReadImportRows[T any](logger *slog.Logger, w http.ResponseWriter, r *http.Request) ([]T, bool) {
	LimitBody(w, r, MaxItemImportBytes)
	if err := r.ParseMultipartForm(MaxItemImportBytes); err != nil {
		BodyError(logger, w, err, "invalid multipart form")
		return nil, false
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		Error(logger, w, http.StatusBadRequest, "missing file field")
		return nil, false
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		Error(logger, w, http.StatusBadRequest, "failed to read file")
		return nil, false
	}

	var rows []T
	if err := json.Unmarshal(data, &rows); err != nil {
		Error(logger, w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return nil, false
	}
	return rows, true
}

// ImportEach runs create for every row in order; a failing row is reported
// with its error text and the others are still created.
func ImportEach[T any](rows []T, create func(T) error) ImportResult {
	result := ImportResult{Errors: []ImportRowError{}}
	for i, row := range rows {
		if err := create(row); err != nil {
			result.Errors = append(result.Errors, ImportRowError{Row: i + 1, Error: err.Error()})
			continue
		}
		result.Created++
	}
	return result
}
