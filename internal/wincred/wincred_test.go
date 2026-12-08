package wincred

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	target := fmt.Sprintf("yanote:test:%d", time.Now().UnixNano())
	defer Delete(target)
	if _, err := Read(target); err != ErrNotFound {
		t.Fatalf("missing entry: %v", err)
	}
	blob := []byte(`{"token":"fake-value-for-test"}`)
	if err := Write(target, &Entry{UserName: "tester", Blob: blob}); err != nil {
		t.Fatal(err)
	}
	e, err := Read(target)
	if err != nil || e.UserName != "tester" || !bytes.Equal(e.Blob, blob) {
		t.Fatalf("%v %+v", err, e)
	}
	if err := Delete(target); err != nil || Exists(target) {
		t.Fatal("delete")
	}
	if err := Delete(target); err != nil {
		t.Fatal("deleting a missing entry is fine")
	}
}
