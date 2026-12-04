package runner

import (
	"sync"
	"testing"
	"time"
)

// Second final review 2026-12-04, B: settleLeave's timer read "left" and,
// before its left() reached the window, the read loop came back to the
// jump host and delivered back(); the timer's left() then came last and the
// window dropped 踏み台に戻りました while the line sat on the jump host.
// Read and delivery are now one step: the second reader delivers second,
// so the last word is back().
func TestReview1204cJumpDeliverOrder(t *testing.T) {
	e := &expecter{}
	var mu sync.Mutex
	var order []string
	gate := make(chan struct{})
	inLeft := make(chan struct{})
	e.OnJumpChange(func() {
		mu.Lock()
		order = append(order, "back")
		mu.Unlock()
	}, func() {
		close(inLeft)
		select { // the timer's goroutine, slow to finish telling the window
		case <-gate:
		case <-time.After(2 * time.Second):
		}
		mu.Lock()
		order = append(order, "left")
		mu.Unlock()
	})
	e.mu.Lock()
	fn := e.jumpFn
	e.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); fn() }() // the timer: jumpBack false → left
	<-inLeft
	e.mu.Lock()
	e.jumpBack = true // the read loop: back at the jump host
	e.mu.Unlock()
	go func() { defer wg.Done(); fn() }()
	time.Sleep(100 * time.Millisecond)
	close(gate)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[len(order)-1] != "back" {
		t.Fatalf("delivered %v: the window was last told left while back at the jump host", order)
	}
}
