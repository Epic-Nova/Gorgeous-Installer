package delta

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checksum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func roundTrip(t *testing.T, base, target []byte) []byte {
	t.Helper()
	dir := t.TempDir()
	a, b, p, out := filepath.Join(dir, "a.zip"), filepath.Join(dir, "b.zip"), filepath.Join(dir, "p.gtd"), filepath.Join(dir, "result.zip")
	writeFile(t, a, base)
	writeFile(t, b, target)
	if err := Create(a, b, p); err != nil {
		t.Fatal(err)
	}
	patch := readFile(t, p)
	if err := Apply(a, p, out, checksum(base), checksum(target), int64(len(target))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, out), target) {
		t.Fatal("wrong reconstructed content")
	}
	if err := Create(a, b, p); err != nil || !bytes.Equal(readFile(t, p), patch) {
		t.Fatalf("repeated encoding changed patch or failed: %v", err)
	}
	return patch
}

func testZIP(t *testing.T, updated bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		z, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := z.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if updated {
		add("config.json", []byte(`{"version":"2.0"}`))
	}
	r := rand.New(rand.NewSource(42))
	data := make([]byte, 128<<10)
	for i := 0; i < 16; i++ {
		r.Read(data)
		if i == 6 && updated {
			data = append(data, []byte("Additional payload")...)
		}
		add(fmt.Sprintf("assets/%d.bin", i), data)
		data = data[:128<<10]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestShiftedZIPEntries(t *testing.T) {
	a, b := testZIP(t, false), testZIP(t, true)
	p := roundTrip(t, a, b)
	t.Logf("ZIP %d B, GTD1 %d B, %.2f%% fewer upload bytes", len(b), len(p), 100*(1-float64(len(p))/float64(len(b))))
	if len(p)*10 >= len(b) {
		t.Fatal("expected shifted compressed entries to match")
	}
}

func TestRoundTrips(t *testing.T) {
	a := bytes.Repeat([]byte("repeat"), 78_032)
	b := bytes.Repeat([]byte{0}, 196_609)
	for name, pair := range map[string][2][]byte{
		"empty":        {nil, nil},
		"literal only": {nil, a},
		"empty target": {b, nil},
		"tiny":         {[]byte("123"), []byte("12")},
		"repeated":     {a, a},
		"zeroes":       {b, b[1:]},
		"reordered":    {bytes.Join([][]byte{a, b}, nil), bytes.Join([][]byte{b, a}, nil)},
		"unrelated":    {a, b},
	} {
		t.Run(name, func(t *testing.T) { roundTrip(t, pair[0], pair[1]) })
	}
}

// Independently assembled GTD1 fixture shared with the PHP decoder. The stored
// ZIP contains a padded config.json and the patch copies its unchanged middle.
func fixture(t *testing.T) ([]byte, []byte, []byte) {
	t.Helper()
	decode := func(s string) []byte {
		decoded, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	base := decode("UEsDBBQAAAAAAAAAIQBeFYH3DQEAAA0BAAALAAAAY29uZmlnLmpzb257InZlcnNpb24iOjF9" + strings.Repeat("ICAg", 85) + "IFBLAQIUABQAAAAAAAAAIQBeFYH3DQEAAA0BAAALAAAAAAAAAAAAAACAAQAAAABjb25maWcuanNvblBLBQYAAAAAAQABADkAAAA2AQAAAAA=")
	target := decode("UEsDBBQAAAAAAAAAIQB6lpTmDQEAAA0BAAALAAAAY29uZmlnLmpzb257InZlcnNpb24iOjJ9" + strings.Repeat("ICAg", 85) + "IFBLAQIUABQAAAAAAAAAIQB6lpTmDQEAAA0BAAALAAAAAAAAAAAAAACAAQAAAABjb25maWcuanNvblBLBQYAAAAAAQABADkAAAA2AQAAAAA=")
	patch := decode("R1REMb1iWvQ/ndPNAh1Ls/vhxcfc4UIvl4GSRUHsCG+yqD9zg4K0a+3Ptg8luqz+n6j2xVIovtfTdgMbFgfg2s+BuQEAAAAAAAABhQIAAABAUEsDBBQAAAAAAAAAIQB6lpTmDQEAAA0BAAALAAAAY29uZmlnLmpzb257InZlcnNpb24iOjJ9ICAgICAgICAgIAEAAAAAAAAAQAAAAPACAAAAVSAgICAgIFBLAQIUABQAAAAAAAAAIQB6lpTmDQEAAA0BAAALAAAAAAAAAAAAAACAAQAAAABjb25maWcuanNvblBLBQYAAAAAAQABADkAAAA2AQAAAAAA")
	return base, target, patch
}

func TestWireFixture(t *testing.T) {
	a, b, patch := fixture(t)
	dir := t.TempDir()
	base, p, out := filepath.Join(dir, "base.zip"), filepath.Join(dir, "patch.gtd"), filepath.Join(dir, "out.zip")
	writeFile(t, base, a)
	writeFile(t, p, patch)
	if err := Apply(base, p, out, checksum(a), checksum(b), int64(len(b))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, out), b) {
		t.Fatal("wire fixture content mismatch")
	}
}

func TestInvalidPatchPreservesOutput(t *testing.T) {
	a, b, clean := fixture(t)
	dir := t.TempDir()
	base, p, out := filepath.Join(dir, "base.zip"), filepath.Join(dir, "patch.gtd"), filepath.Join(dir, "out.zip")
	writeFile(t, base, a)
	writeFile(t, out, []byte("preserve"))
	changed := func(pos int, data ...byte) []byte {
		result := bytes.Clone(clean)
		copy(result[pos:], data)
		return result
	}
	for name, invalid := range map[string][]byte{
		"bad magic":       changed(0, 'E'),
		"bad base":        changed(4, 0),
		"bad target":      changed(36, 0),
		"bad size":        changed(68, 255),
		"short header":    clean[:15],
		"short offset":    clean[:147],
		"short data":      clean[:90],
		"short size":      clean[:79],
		"zero data":       changed(80, 0),
		"zero copy":       changed(157, 0),
		"unknown opcode":  changed(76, 4),
		"oversized data":  changed(77, 255),
		"oversized copy":  changed(154, 255),
		"offset overflow": changed(146, 255, 255, 255, 255, 255, 255, 255, 255),
		"past base end":   changed(153, 170),
		"early end":       changed(76, 0),
		"missing end":     clean[:len(clean)-1],
		"extra byte":      append(bytes.Clone(clean), 0),
		"changed content": changed(82, 0),
	} {
		t.Run(name, func(t *testing.T) {
			writeFile(t, p, invalid)
			if err := Apply(base, p, out, checksum(a), checksum(b), int64(len(b))); err == nil {
				t.Fatal("accepted bad patch")
			}
			if string(readFile(t, out)) != "preserve" {
				t.Fatal("changed original output")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 3 {
				t.Fatalf("unexpected temporary files: %v %v", files, err)
			}
		})
	}
}

func TestInputChecks(t *testing.T) {
	a, b, patch := fixture(t)
	dir := t.TempDir()
	base, p, out := filepath.Join(dir, "base.zip"), filepath.Join(dir, "patch.gtd"), filepath.Join(dir, "out.zip")
	writeFile(t, base, a)
	writeFile(t, p, patch)
	for _, test := range []struct {
		base, target string
		size         int64
	}{
		{"", checksum(b), 389},
		{checksum(a), strings.Repeat("z", 64), 389},
		{checksum(b), checksum(b), 389},
		{checksum(a), checksum(a), 389},
		{checksum(a), checksum(b), -1},
		{checksum(a), checksum(b), MaxFileSize + 1},
		{checksum(a), checksum(b), 390},
	} {
		if err := Apply(base, p, out, test.base, test.target, test.size); err == nil {
			t.Fatal("accepted invalid release metadata")
		}
	}
	if err := Create(base, p, base); err == nil || !bytes.Equal(readFile(t, base), a) {
		t.Fatal("overwrote base")
	}
	if err := Apply(base, p, p, checksum(a), checksum(b), 389); err == nil || !bytes.Equal(readFile(t, p), patch) {
		t.Fatal("overwrote patch")
	}
	writeFile(t, base, b)
	if err := Apply(base, p, out, checksum(a), checksum(b), 389); err == nil {
		t.Fatal("accepted wrong baseline with identical copy region")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("invalid update created output")
	}
}

func TestRecordLimit(t *testing.T) {
	record := append(binary.BigEndian.AppendUint32([]byte{opData}, 1), 1)
	stream := bytes.Repeat(record, maxRecords+1)
	err := replay(bufio.NewReader(bytes.NewReader(append(stream, opEnd))), nil, 0, io.Discard, maxRecords+1)
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("expected record limit, got %v", err)
	}
}
