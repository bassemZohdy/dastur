package dastur_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	dastur "github.com/bassemZohdy/dastur/sdk/go"
)

// A stand-in for a Verdict, so that the example runs by itself.
func runtime() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if string(body) != `{"input":{"amount":40},"policy":"refund-approval"}` {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"code":"POLICY_NOT_FOUND","message":"policy \"nope\" is not in the loaded bundle"}}`)
			return
		}
		io.WriteString(w, `{"status":"FIRED","outcome":"APPROVE","reason":"Small refunds are approved","obligations":[],
			"trace":{"policy":"refund-approval","version":3,"bundle":"sha256:0","mode":"enforce","evaluated":[]}}`)
	}))
}

func Example() {
	srv := runtime()
	defer srv.Close()

	verdict, err := dastur.New(srv.URL, dastur.WithAPIKey("the key of the runtime"))
	if err != nil {
		panic(err)
	}
	d, err := verdict.Decide(context.Background(), dastur.Request{Policy: "refund-approval", Input: map[string]any{"amount": 40}})
	if err != nil {
		fmt.Println("no decision, so no refund:", err)
		return
	}
	fmt.Println(d.Status, d.Outcome, d.Is("APPROVE"), d.Reason)

	// An error is never a decision.
	_, err = verdict.Decide(context.Background(), dastur.Request{Policy: "nope"})
	var e *dastur.Error
	if errors.As(err, &e) {
		fmt.Println(e.Code)
	}
	// Output:
	// FIRED APPROVE true Small refunds are approved
	// POLICY_NOT_FOUND
}
