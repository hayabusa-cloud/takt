// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package takt_test

import (
	"fmt"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
)

type readings struct {
	kont.Phantom[int]
	values []int
}

// This in-memory source has one slot. Each use of the slot gets a fresh
// generation so a previous subscription cannot cancel its replacement.
type readingSource struct {
	generation uint64
	id         takt.RouteID
	values     []int
}

func (s *readingSource) Subscribe(op kont.Operation) (takt.RouteID, error) {
	if !s.id.IsZero() {
		return takt.RouteID{}, iox.ErrWouldBlock
	}
	s.generation++
	s.id = takt.NewRouteID(1, s.generation)
	s.values = op.(readings).values
	return s.id, nil
}

func (s *readingSource) Cancel(id takt.RouteID) error {
	if id.IsZero() || id != s.id {
		return takt.ErrUnknownSubscription
	}
	s.values = nil // The next poll still owes a final event.
	return nil
}

func (s *readingSource) Poll(out []takt.StreamCompletion[int]) (int, error) {
	if s.id.IsZero() {
		return 0, nil
	}
	c := takt.StreamCompletion[int]{ID: s.id}
	if len(s.values) > 0 {
		c.Value, c.HasValue = s.values[0], true
		s.values = s.values[1:]
		c.More = len(s.values) > 0
	}
	if !c.More {
		s.id = takt.RouteID{}
		s.values = nil
	}
	out[0] = c
	return 1, nil
}

// A zero reading is a value. The final event after cancellation carries none.
func ExampleSubscriptionLoop() {
	source := &readingSource{}
	loop := takt.NewSubscriptionLoop[*readingSource, int](source, 1, takt.WithMaxStreamCompletions(1))
	defer loop.Drain()

	sub, err := loop.Subscribe(readings{values: []int{0, 7}})
	if err != nil {
		panic(err)
	}
	poll := func() {
		events, err := loop.Poll()
		if err != nil {
			panic(err)
		}
		for _, event := range events {
			if event.HasValue {
				fmt.Println("reading", event.Value)
			}
			fmt.Println("final", event.Final, "error", event.EventErr)
		}
	}

	poll()
	if err := loop.Cancel(sub); err != nil {
		panic(err)
	}
	fmt.Println("pending after cancel", loop.Pending())
	poll()
	fmt.Println("pending after final event", loop.Pending())
	// Output:
	// reading 0
	// final false error <nil>
	// pending after cancel 1
	// final true error <nil>
	// pending after final event 0
}
