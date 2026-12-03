package wgstat

import (
	"fmt"
	"testing"
)

// SC-025-a: a count that is negative or not a finite number is rejected rather
// than converted to an arbitrary uint64.
func TestHumanTransferRejectsNonsenseCounts(t *testing.T) {
	for _, in := range []string{
		"transfer: NaN MiB received, 1 KiB sent",
		"transfer: 1 KiB received, Inf GiB sent",
		"transfer: -5 KiB received, 1 KiB sent",
		"transfer: 1e300 TiB received, 1 KiB sent",
	} {
		if rx, tx, err := ParseHumanTransfer(in); err == nil {
			t.Errorf("%q parsed as rx=%d tx=%d, want an error", in, rx, tx)
		}
	}
}

// FuzzParseTransfer: no input panics, and a well-formed line round-trips.
func FuzzParseTransfer(f *testing.F) {
	f.Add("key=\t31184\t6790\n", uint64(31184), uint64(6790))
	f.Add("1\t2", uint64(0), uint64(0))
	f.Add("", uint64(1), uint64(1<<63))
	f.Fuzz(func(t *testing.T, raw string, rx, tx uint64) {
		_, _, _ = ParseTransfer(raw)
		gotRx, gotTx, err := ParseTransfer(fmt.Sprintf("peerkey\t%d\t%d\n", rx, tx))
		if err != nil || gotRx != rx || gotTx != tx {
			t.Fatalf("round trip of %d/%d = %d/%d, %v", rx, tx, gotRx, gotTx, err)
		}
	})
}

// FuzzParseHumanTransfer: no input panics.
func FuzzParseHumanTransfer(f *testing.F) {
	f.Add("transfer: 31.22 MiB received, 6.79 MiB sent")
	f.Add("transfer: 92 B received, 799.47 KiB sent")
	f.Add("transfer: NaN B received, 1 B sent")
	f.Fuzz(func(t *testing.T, in string) { _, _, _ = ParseHumanTransfer(in) })
}

// FuzzParseHandshake: no input panics.
func FuzzParseHandshake(f *testing.F) {
	f.Add("1733220000")
	f.Add("")
	f.Fuzz(func(t *testing.T, in string) { _, _ = ParseHandshake(in) })
}
