package operator_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// logTimes returns the times of the log lines of the operator whose message
// is msg.
func (w *world) logTimes(msg string) []time.Time {
	var out []time.Time
	for _, line := range strings.Split(w.log.text(), "\n") {
		var l struct {
			Time time.Time `json:"time"`
			Msg  string    `json:"msg"`
		}
		if json.Unmarshal([]byte(line), &l) == nil && l.Msg == msg {
			out = append(out, l.Time)
		}
	}
	return out
}

func (w *world) latestVersion(id string) float64 {
	w.t.Helper()
	v, _ := w.get("/v1/policies/" + id)["latestVersion"].(float64)
	return v
}

// The API server goes away for several seconds: the open watch is dropped
// and connections are refused. The operator reconnects with growing pauses,
// loses nothing that was changed meanwhile (an edit, a new object, a
// deletion), and does not touch what did not change.
func TestOperatorSurvivesAnAPIServerOutage(t *testing.T) {
	for _, tc := range []struct {
		name string
		gone bool // the first watch after the outage is told that its version is too old, so the operator lists again
	}{
		{"the watch resumes where it stopped", false},
		{"the watch is told its version is too old and everything is listed again", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := start(t, []string{"DASTUR_STUDIO_AUTH_TOKEN=" + studioToken}, studioToken)
			const n = 20
			for i := 0; i < n; i++ {
				w.apply("policies", scaleName(i), window(scaleName(i), 22))
			}
			for i := 0; i < n; i++ {
				w.eventually("the first publish", "policies", scaleName(i), published(1))
			}
			time.Sleep(1500 * time.Millisecond) // the status patches have come back as events

			// What every object looks like before: its resource version.
			before := map[string]any{}
			w.api.mu.Lock()
			for k, o := range w.api.objects {
				before[k] = o["metadata"].(map[string]any)["resourceVersion"]
			}
			patchesBefore := w.api.patches
			w.api.mu.Unlock()

			down := time.Now()
			restore := w.api.outage()
			time.Sleep(300 * time.Millisecond)
			// Changes made while the operator cannot see them.
			w.apply("policies", scaleName(0), window(scaleName(0), 23)) // an edit
			w.apply("policies", "late", window("late", 21))             // a new object
			w.api.delete("policies", scaleName(1))                      // a deletion, held by the finalizer
			time.Sleep(5*time.Second - time.Since(down))
			if tc.gone {
				w.api.goneOnce()
			}
			up := time.Now()
			restore()

			// Nothing is lost.
			recovered := func() time.Duration { return time.Since(up).Round(10 * time.Millisecond) }
			w.eventually("the edit made during the outage", "policies", scaleName(0), published(2))
			w.eventually("the object created during the outage", "policies", "late", published(1))
			w.eventuallyGone("policies", scaleName(1))
			t.Logf("every change of the outage was in place %s after the API server came back", recovered())
			if r := recovered(); r > 15*time.Second {
				t.Errorf("recovery took %s after the API server came back", r)
			}
			if got := w.latestVersion(scaleName(0)); got != 2 {
				t.Errorf("the edited policy has version %v in Studio", got)
			}
			if sum := w.get("/v1/policies/" + scaleName(1)); sum["retired"] != true {
				t.Errorf("the policy of the deleted object was not retired: %v", sum)
			}

			// The reconnects were made with growing pauses. The operator logs
			// each failed watch, then waits 1s, 2s, 4s ... before the next
			// attempt. A timer never fires early, so the time between two
			// log lines is at least the pause that followed the first. A
			// loaded machine can only add time to that gap, so this is a
			// lower bound the test can rely on at any speed.
			ended := w.logTimes("the watch ended")
			if len(ended) < 3 || len(ended) > 5 {
				t.Errorf("the watch ended %d times in an outage of 5s; with pauses of 1s, 2s, 4s it should be 3 or 4", len(ended))
			}
			for i := 1; i < len(ended); i++ {
				want := min(time.Second<<(i-1), 30*time.Second)
				if gap := ended[i].Sub(ended[i-1]); gap < want {
					t.Errorf("the pause before reconnect %d was %s, want at least %s", i, gap, want)
				}
			}
			if tc.gone && len(w.logTimes("the Policy objects could not be listed")) != 0 {
				t.Errorf("listing failed after the API server came back")
			}

			// What did not change was not touched: same resource version,
			// same version in Studio. Only the edit, the new object and the
			// deletion cost a write: a status patch, a finalizer and a
			// status, a finalizer taken off.
			time.Sleep(2500 * time.Millisecond) // two more passes
			w.api.mu.Lock()
			for k, o := range w.api.objects {
				if k == "policies/"+scaleName(0) || k == "policies/late" {
					continue
				}
				if rv := o["metadata"].(map[string]any)["resourceVersion"]; rv != before[k] {
					t.Errorf("%s was written to after the outage: resource version %v, was %v", k, rv, before[k])
				}
			}
			delta := w.api.patches - patchesBefore
			w.api.mu.Unlock()
			// 4 are needed. A fifth or sixth is a status written twice: a
			// pass that runs between a patch and the event that reports it
			// still holds the old status, and writes the same one again
			// (the API server does not change the object for it). A write
			// for each of the 20 objects would be a republish storm.
			if delta > 8 {
				t.Errorf("%d writes after the outage; the edit, the new object and the deletion need 4", delta)
			}
			for i := 2; i < n; i++ {
				if got := w.latestVersion(scaleName(i)); got != 1 {
					t.Errorf("%s was published again: version %v", scaleName(i), got)
				}
			}
			if got := w.latestVersion("late"); got != 1 {
				t.Errorf("late has version %v", got)
			}
		})
	}
}
