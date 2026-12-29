// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt_test

import (
	"testing"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
)

func TestLoopClearsBorrowedResultsOnReturn(t *testing.T) {
	for _, boundary := range []string{"idle-run", "fatal-poll", "fatal-run"} {
		t.Run(boundary, func(t *testing.T) {
			b := &boundedBackend{}
			if boundary != "idle-run" {
				b.moreAt = 2
			}
			l := takt.NewLoop[*boundedBackend, int](b, 2, takt.WithMaxCompletions(2))
			defer l.Drain()
			for i := range 2 {
				if _, _, err := l.SubmitExpr(kont.ExprPerform(numberedOp{i + 1})); err != nil {
					t.Fatal(err)
				}
			}
			borrowed, err := l.Poll()
			if err != nil || len(borrowed) == 0 {
				t.Fatalf("first batch: %v, %v", borrowed, err)
			}
			if cap(borrowed) != len(borrowed) {
				t.Fatalf("borrowed %d results with capacity %d", len(borrowed), cap(borrowed))
			}
			if boundary == "fatal-poll" {
				_, err = l.Poll()
			} else {
				_, err = l.Run()
			}
			if err != l.Failed() {
				t.Fatal(err)
			}
			for _, value := range borrowed {
				if value != 0 {
					t.Fatal("expired result retained", borrowed)
				}
			}
		})
	}
}

func TestRunKeepsResultsOutOfPollBuffer(t *testing.T) {
	l := takt.NewLoop[*boundedBackend, *int](&boundedBackend{}, 2, takt.WithMaxCompletions(1))
	defer l.Drain()
	var values [3]int
	submit := func(id int) {
		t.Helper()
		m := kont.ExprMap(kont.ExprPerform(numberedOp{id}), func(i int) *int { return &values[i] })
		if _, done, err := l.SubmitExpr(m); err != nil || done {
			t.Fatalf("submit %d: done=%v err=%v", id, done, err)
		}
	}
	submit(0)
	borrowed, err := l.Poll()
	if err != nil || len(borrowed) != 1 || borrowed[0] != &values[0] {
		t.Fatalf("Poll returned %v, %v", borrowed, err)
	}
	submit(1)
	submit(2)
	owned, err := l.Run()
	if err != nil || len(owned) != 2 || owned[0] != &values[1] || owned[1] != &values[2] {
		t.Fatalf("Run returned %v, %v", owned, err)
	}
	// Probe expired storage to detect a second reference to the last Run result.
	if borrowed[0] != nil {
		t.Fatal("Run left a result in the poll buffer")
	}
}
