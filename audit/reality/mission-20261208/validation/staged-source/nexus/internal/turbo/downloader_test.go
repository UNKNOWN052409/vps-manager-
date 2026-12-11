package turbo

import (
	"testing"

	"github.com/omega-vps/nexus/internal/fleet"
)

func TestPlanChunksCoversFileInOrder(t *testing.T) {
	chunks := planChunks(10, 3, 2, 3)
	if len(chunks) != 3 {
		t.Fatalf("got %d chunks, want 3", len(chunks))
	}
	want := []byteRange{{0, 3}, {4, 7}, {8, 9}}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %+v, want %+v", i, chunks[i], want[i])
		}
	}
}

func TestPlanChunksCapsAtFileSizeAnd64(t *testing.T) {
	chunks := planChunks(5, 99, 99, 99)
	if len(chunks) != 5 {
		t.Fatalf("small file chunks = %d, want 5", len(chunks))
	}
	chunks = planChunks(1024*1024, 1000, 1000, 1000)
	if len(chunks) != 64 {
		t.Fatalf("large requested chunks = %d, want cap 64", len(chunks))
	}
}

func TestPickCandidateSkipsTried(t *testing.T) {
	candidates := []candidate{{Node: makeTestDownloadNode("a")}, {Node: makeTestDownloadNode("b")}, {Node: makeTestDownloadNode("c")}}
	tried := map[string]bool{"a": true}
	got := pickCandidate(0, 0, candidates, tried)
	if got.Node == nil || got.Node.ID != "b" {
		t.Fatalf("got %v, want b", got.Node)
	}
}

func TestParseSingleHTTPRange(t *testing.T) {
	cases := []struct {
		header string
		size   int64
		want   byteRange
	}{
		{"bytes=0-9", 100, byteRange{0, 9}},
		{"bytes=10-", 100, byteRange{10, 99}},
		{"bytes=-10", 100, byteRange{90, 99}},
		{"bytes=0-999", 100, byteRange{0, 99}},
	}
	for _, tc := range cases {
		got, err := parseSingleHTTPRange(tc.header, tc.size)
		if err != nil {
			t.Fatalf("%s returned error: %v", tc.header, err)
		}
		if got != tc.want {
			t.Fatalf("%s = %+v, want %+v", tc.header, got, tc.want)
		}
	}
}

func TestParseSingleHTTPRangeRejectsInvalid(t *testing.T) {
	bad := []string{"items=0-1", "bytes=", "bytes=0-1,2-3", "bytes=20-10", "bytes=100-101", "bytes=-0"}
	for _, header := range bad {
		if _, err := parseSingleHTTPRange(header, 100); err == nil {
			t.Fatalf("%s unexpectedly accepted", header)
		}
	}
}

func TestPlanChunksForRangeOffsetsChunks(t *testing.T) {
	chunks := planChunksForRange(100, 109, 3, 2, 2)
	want := []byteRange{{100, 103}, {104, 107}, {108, 109}}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks, want %d", len(chunks), len(want))
	}
	for i := range want {
		if chunks[i] != want[i] {
			t.Fatalf("chunk %d = %+v, want %+v", i, chunks[i], want[i])
		}
	}
}

func makeTestDownloadNode(id string) *fleet.Node { return &fleet.Node{ID: id, Offering: fleet.Offering{BWGB: 1000}} }
