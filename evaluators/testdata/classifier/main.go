// Command classifier is a tiny classifier that speaks the evaluator
// protocol of spec/evaluator-protocol.md: it takes {"text", "labels"} and
// answers {"scores": {label: score}} from a table of keywords. The tests
// of the evaluators package run it as a separate process, so the HTTP
// boundary is a real one.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
)

var keywords = map[string][]string{
	"toxicity": {"fool", "idiot", "stupid"},
	"spam":     {"free", "winner", "click"},
}

func score(text, label string) *float64 {
	words, ok := keywords[label]
	if !ok {
		return nil // a label this classifier does not know
	}
	lower := strings.ToLower(text)
	s := 0.05
	for _, w := range words {
		if strings.Contains(lower, w) {
			s += 0.45
		}
	}
	if s > 0.99 {
		s = 0.99
	}
	return &s
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "address to listen on")
	flag.Parse()
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text   *string  `json:"text"`
			Labels []string `json:"labels"`
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.Text == nil {
			http.Error(w, "a POST with text and labels is needed", http.StatusBadRequest)
			return
		}
		scores := map[string]*float64{}
		for _, l := range req.Labels {
			scores[l] = score(*req.Text, l)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"scores": scores})
	})
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("listening on", l.Addr())
	fmt.Fprintln(os.Stderr, http.Serve(l, nil))
	os.Exit(1)
}
