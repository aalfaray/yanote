package instance

import (
	"testing"
	"time"
)

func TestSlotsAndFocusForwarding(t *testing.T) {
	dir := t.TempDir()
	a, err := Acquire(dir)
	if err != nil || a.N != 0 {
		t.Fatalf("first window: %v %v", a, err)
	}
	b, err := Acquire(dir)
	if err != nil || b.N != 1 {
		t.Fatalf("second window must get slot 1: %v %v", b, err)
	}
	got := make(chan string, 1)
	b.Listen(func(tab string) { got <- tab })
	if !Forward(dir, 1, "tab-7") {
		t.Fatal("forward failed")
	}
	select {
	case tab := <-got:
		if tab != "tab-7" {
			t.Fatal(tab)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("focus request not received")
	}
	if Forward(dir, 5, "x") {
		t.Fatal("no window holds slot 5")
	}
	a.Release()
	c, err := Acquire(dir)
	if err != nil || c.N != 0 {
		t.Fatalf("a released slot is reused: %v %v", c, err)
	}
	b.Release()
	c.Release()
	if SessionFile(dir, 0) != "" || SessionFile(dir, 2) == "" {
		t.Fatal("slot 0 keeps app-config.json; others their own file")
	}
}
