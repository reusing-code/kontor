package httputil

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"
)

func TestPageQuery(t *testing.T) {
	for _, tt := range []struct {
		query string
		want  PageRequest
	}{
		{"", PageRequest{Limit: 100}},
		{"limit=20&offset=40", PageRequest{Limit: 20, Offset: 40}},
		{"limit=500", PageRequest{Limit: 500}},
		{"limit=600", PageRequest{Limit: 500}},
		{"limit=all", PageRequest{All: true}},
		{"limit=all&offset=40", PageRequest{All: true}},
	} {
		query, err := url.ParseQuery(tt.query)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := PageQuery(query); err != nil || got != tt.want {
			t.Errorf("%q = %+v, %v; want %+v", tt.query, got, err, tt.want)
		}
	}
}

func TestPageQuery_Invalid(t *testing.T) {
	for query, want := range map[string]string{
		"limit=0":    "invalid limit",
		"limit=-5":   "invalid limit",
		"limit=abc":  "invalid limit",
		"limit=ALL":  "invalid limit",
		"offset=-1":  "invalid offset",
		"offset=abc": "invalid offset",
	} {
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := PageQuery(values); err == nil || err.Error() != want {
			t.Errorf("%q: err = %v, want %q", query, err, want)
		}
	}
}

func numbers(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func TestPageOf(t *testing.T) {
	for _, tt := range []struct {
		name   string
		items  []int
		req    PageRequest
		want   []int
		offset int
	}{
		{"first page", numbers(5), PageRequest{Limit: 2}, []int{0, 1}, 0},
		{"exactly limit rows", numbers(3), PageRequest{Limit: 3}, []int{0, 1, 2}, 0},
		{"second page of limit+1 rows", numbers(4), PageRequest{Limit: 3, Offset: 3}, []int{3}, 3},
		{"offset past the end", numbers(4), PageRequest{Limit: 3, Offset: 9}, []int{}, 4},
		{"empty list", nil, PageRequest{Limit: 3}, []int{}, 0},
		{"zero value is the first default page", numbers(101), PageRequest{}, numbers(100), 0},
		{"limit over the maximum", numbers(501), PageRequest{Limit: 9999}, numbers(500), 0},
		{"all", numbers(501), PageRequest{All: true}, numbers(501), 0},
		{"all of an empty list", nil, PageRequest{All: true}, []int{}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			page := PageOf(tt.items, tt.req)
			if page.Items == nil || !slices.Equal(page.Items, tt.want) {
				t.Errorf("items = %v, want %v", page.Items, tt.want)
			}
			if page.Offset != tt.offset || page.Total != len(tt.items) {
				t.Errorf("offset = %d, total = %d; want %d, %d", page.Offset, page.Total, tt.offset, len(tt.items))
			}
		})
	}
}

func TestPageOf_JSON(t *testing.T) {
	body, err := json.Marshal(PageOf([]int(nil), PageRequest{}))
	if err != nil || string(body) != `{"items":[],"offset":0,"total":0}` {
		t.Errorf("json = %s, %v", body, err)
	}
}
