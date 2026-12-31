package httputil

import (
	"errors"
	"net/url"
	"strconv"
)

const (
	defaultPageLimit = 100
	maxPageLimit     = 500
)

// PageRequest asks for up to Limit items starting at Offset, or with All for
// the whole list. The zero value is the first page of the default size.
type PageRequest struct {
	Limit  int
	Offset int
	All    bool
}

// PageQuery reads limit (default 100, positive, at most 500) and offset
// (default 0, not negative) of a list paged by offset. limit=all asks for the
// whole list and ignores offset.
func PageQuery(query url.Values) (PageRequest, error) {
	rawLimit := query.Get("limit")
	if rawLimit == "all" {
		return PageRequest{All: true}, nil
	}
	req := PageRequest{Limit: defaultPageLimit}
	if rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit <= 0 {
			return PageRequest{}, errors.New("invalid limit")
		}
		req.Limit = min(limit, maxPageLimit)
	}
	if raw := query.Get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			return PageRequest{}, errors.New("invalid offset")
		}
		req.Offset = offset
	}
	return req, nil
}

// Page is one page of a list: Offset is the position of its first item in the
// whole list (at most Total), Total the number of items on all pages.
type Page[T any] struct {
	Items  []T `json:"items"`
	Offset int `json:"offset"`
	Total  int `json:"total"`
}

// PageOf cuts the requested page out of a sorted list; an offset past the end
// gives an empty page. Items is never nil.
func PageOf[T any](items []T, req PageRequest) Page[T] {
	start, end := 0, len(items)
	if !req.All {
		limit := req.Limit
		if limit <= 0 {
			limit = defaultPageLimit
		}
		start = min(max(req.Offset, 0), len(items))
		end = start + min(limit, maxPageLimit, len(items)-start)
	}
	page := Page[T]{Items: items[start:end], Offset: start, Total: len(items)}
	if page.Items == nil {
		page.Items = []T{}
	}
	return page
}
