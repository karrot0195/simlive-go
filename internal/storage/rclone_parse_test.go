package storage

import "testing"

func TestParseLsjson(t *testing.T) {
	data := []byte(`[
		{"Path":"vod_000.ts","Name":"vod_000.ts","Size":514368,"IsDir":false,"ModTime":"2026-11-14T14:30:23Z"},
		{"Path":"vod_001.ts","Name":"vod_001.ts","Size":0,"IsDir":false,"ModTime":"2026-11-14T14:30:24Z"},
		{"Path":"sub","Name":"sub","Size":-1,"IsDir":true,"ModTime":"2026-11-14T14:30:25Z"}
	]`)
	files, err := parseLsjson(data)
	if err != nil {
		t.Fatalf("parseLsjson: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %d, want 3", len(files))
	}
	if files[0].Name != "vod_000.ts" || files[0].Size != 514368 || files[0].IsDir {
		t.Fatalf("files[0] = %+v", files[0])
	}
	if files[1].Size != 0 {
		t.Fatalf("files[1].Size = %d, want 0", files[1].Size)
	}
	if !files[2].IsDir {
		t.Fatalf("files[2] should be a dir: %+v", files[2])
	}
}

func TestParseLsjsonEmpty(t *testing.T) {
	files, err := parseLsjson(nil)
	if err != nil {
		t.Fatalf("parseLsjson(nil): %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("files = %d, want 0", len(files))
	}
}

func TestParseLsjsonMalformed(t *testing.T) {
	if _, err := parseLsjson([]byte(`not json`)); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}
