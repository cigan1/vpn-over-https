package wgstat

import "testing"

func TestParseTransferReadsTwoByteCounts(t *testing.T) {
	rx, tx, err := ParseTransfer("31184\t6800\n")
	if err != nil {
		t.Fatalf("ParseTransfer: %v", err)
	}
	if rx != 31184 || tx != 6800 {
		t.Errorf("got rx=%d tx=%d, want 31184/6800", rx, tx)
	}
}

// The real format, captured from a live tunnel: the peer key comes first.
func TestParseTransferReadsThePeerKeyPrefixedForm(t *testing.T) {
	out := "b9YNCBcd+tBJkISVY3FB4c/9ksfO8MAJb2kBTG2IYl8=\t204364\t174000\n"
	rx, tx, err := ParseTransfer(out)
	if err != nil {
		t.Fatalf("ParseTransfer: %v", err)
	}
	if rx != 204364 || tx != 174000 {
		t.Errorf("got rx=%d tx=%d, want 204364/174000", rx, tx)
	}
}

func TestParseTransferSumsMultiplePeers(t *testing.T) {
	out := "keyA\t100\t10\nkeyB\t200\t20\n"
	rx, tx, err := ParseTransfer(out)
	if err != nil {
		t.Fatalf("ParseTransfer: %v", err)
	}
	if rx != 300 || tx != 30 {
		t.Errorf("got %d/%d, want 300/30", rx, tx)
	}
}

func TestParseTransferHandlesZero(t *testing.T) {
	rx, tx, err := ParseTransfer("0\t0")
	if err != nil {
		t.Fatalf("ParseTransfer: %v", err)
	}
	if rx != 0 || tx != 0 {
		t.Errorf("got %d/%d, want 0/0", rx, tx)
	}
}

func TestParseTransferRejectsShortOutput(t *testing.T) {
	if _, _, err := ParseTransfer("12345"); err == nil {
		t.Error("expected an error for a single field")
	}
}

func TestParseHandshakeReadsTimestamp(t *testing.T) {
	got, err := ParseHandshake("1796173444")
	if err != nil {
		t.Fatalf("ParseHandshake: %v", err)
	}
	if got != 1796173444 {
		t.Errorf("got %d", got)
	}
}

func TestParseHandshakeZeroMeansNever(t *testing.T) {
	got, err := ParseHandshake("0")
	if err != nil {
		t.Fatalf("ParseHandshake: %v", err)
	}
	if got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}

func TestParseHandshakeUsesTimestampsNotDigitsInPeerKeys(t *testing.T) {
	got, err := ParseHandshake("b9YnC1=\t1796173444\nkey2=\t0\nkey3=\t1796173400\n")
	if err != nil || got != 1796173444 {
		t.Fatalf("latest handshake = %d, %v", got, err)
	}
}

// The regression: the pretty line puts the number before the word "received",
// so a "received: N" regex silently reads zero on a busy tunnel.
func TestParseHumanTransferReadsNumberBeforeTheWord(t *testing.T) {
	rx, tx, err := ParseHumanTransfer("  transfer: 31.22 MiB received, 6.79 MiB sent\n")
	if err != nil {
		t.Fatalf("ParseHumanTransfer: %v", err)
	}
	if rx == 0 {
		t.Error("received parsed as zero on a line that reports 31.22 MiB")
	}
	rxValue := 31.22 * 1024 * 1024
	wantRx := uint64(rxValue)
	if rx != wantRx {
		t.Errorf("rx=%d, want %d", rx, wantRx)
	}
	txValue := 6.79 * 1024 * 1024
	wantTx := uint64(txValue)
	if tx != wantTx {
		t.Errorf("tx=%d, want %d", tx, wantTx)
	}
}

func TestParseHumanTransferReadsBytesAndKilobytes(t *testing.T) {
	rx, tx, err := ParseHumanTransfer("transfer: 148 B received, 1.5 KiB sent")
	if err != nil {
		t.Fatalf("ParseHumanTransfer: %v", err)
	}
	if rx != 148 {
		t.Errorf("rx=%d, want 148", rx)
	}
	if tx != 1536 {
		t.Errorf("tx=%d, want 1536", tx)
	}
}

func TestParseHumanTransferRejectsMissingLine(t *testing.T) {
	if _, _, err := ParseHumanTransfer("interface: utun9\n"); err == nil {
		t.Error("expected an error when no transfer line exists")
	}
}
