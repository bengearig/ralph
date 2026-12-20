package taskmanager

import "testing"

func TestRecordPending(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		r    Record
		want Pending
	}{
		{"no key", Record{ContentHash: "a"}, PendingCreate},
		{"different hash", Record{Key: "K-1", ContentHash: "a"}, PendingUpdate},
		{"equal hash", Record{Key: "K-1", ContentHash: "b"}, PendingNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.r.Pending("b"); got != tt.want {
				t.Fatalf("Pending = %q, want %q", got, tt.want)
			}
		})
	}
}
