package library

import (
	"context"
	"fmt"
	"testing"
)

type browseCapFake struct{ entries []RemoteEntry }

func (f *browseCapFake) List(context.Context, string) ([]RemoteEntry, error) { return f.entries, nil }
func (f *browseCapFake) ListTree(context.Context, func(RemoteEntry) error) (int, error) {
	return 0, nil
}
func (f *browseCapFake) Open(context.Context, string) (RemoteObject, error) { return nil, nil }
func (f *browseCapFake) Stat(context.Context, string) (RemoteEntry, error) { return RemoteEntry{}, nil }
func (f *browseCapFake) Incomplete() bool                                  { return false }
func (f *browseCapFake) Close()                                            {}

// The picker cap must cut the folder-first order, never the server's raw order:
// a directory where files sort ahead of every folder used to truncate into a
// listing of pure files, leaving no folder to enter or select.
func TestListRemoteCapKeepsFolders(t *testing.T) {
	entries := make([]RemoteEntry, 0, maxRemoteBrowseEntries+300)
	for i := 0; i < maxRemoteBrowseEntries; i++ {
		entries = append(entries, RemoteEntry{Path: fmt.Sprintf("afile%04d.mp3", i), Name: fmt.Sprintf("afile%04d.mp3", i)})
	}
	for i := 0; i < 300; i++ {
		entries = append(entries, RemoteEntry{Path: fmt.Sprintf("zfolder%03d", i), Name: fmt.Sprintf("zfolder%03d", i), IsDir: true})
	}
	listing, err := listRemote(context.Background(), &browseCapFake{entries}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != maxRemoteBrowseEntries || !listing.Truncated {
		t.Fatalf("entries=%d truncated=%v", len(listing.Entries), listing.Truncated)
	}
	// All 300 folders survive the cap and sit at the head of the listing.
	for i, e := range listing.Entries {
		if i < 300 && !e.IsDir {
			t.Fatalf("folder block broken at %d: %+v", i, e)
		}
		if i >= 300 && e.IsDir {
			t.Fatalf("folders not contiguous: %d", i)
		}
	}
	if !listing.Entries[0].IsDir || listing.Entries[299].Path != "zfolder299" {
		t.Fatalf("folder head wrong: %v … %v", listing.Entries[0], listing.Entries[299])
	}
}
