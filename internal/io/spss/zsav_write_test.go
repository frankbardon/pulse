package spss

// ZSAV WRITE (#680). The compressed bytes are never pinned: compress/flate's
// output is not a contract across Go releases. What is pinned instead is
// everything a reader depends on — the header pair ($FL3, flag 2), the block
// index's geometry, the pinned level and block size (checked by recompressing
// each block's own inflated bytes in-process), and the round trip: a ZSAV
// written by this package reads back equal to its bytecode twin.

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"io"
	"math/rand"
	"testing"

	"github.com/frankbardon/pulse/encoding"
	perr "github.com/frankbardon/pulse/errors"
	pio "github.com/frankbardon/pulse/internal/io"
	"github.com/frankbardon/pulse/internal/spsstest"
	"github.com/spf13/afero"
)

// exportTo writes cohort out through the Writer's cohort path at path, the
// way `pulse export spss -o path` does, and returns the file.
func exportTo(t *testing.T, fs afero.Fs, cohort, path string, opts WriterOptions) []byte {
	t.Helper()
	w := NewWriter(fs, path, opts)
	if _, err := w.WriteCohort(context.Background(), pio.CohortSource{FS: fs, Path: cohort}); err != nil {
		t.Fatalf("WriteCohort -> %s: %v", path, err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close %s: %v", path, err)
	}
	out, err := afero.ReadFile(fs, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return out
}

// TestWriter_ZSAVRoundTripsToItsBytecodeTwin is the acceptance round trip:
// a `.zsav` target path selects ZSAV with no flag, and the file reads back —
// flat cases, rendered rows and re-imported cohort — equal to the same
// cohort written as bytecode and as uncompressed.
func TestWriter_ZSAVRoundTripsToItsBytecodeTwin(t *testing.T) {
	t.Parallel()

	fs, cohort, _ := importFixture(t, richSpec())
	zsav := exportTo(t, fs, cohort, "out.zsav", WriterOptions{})
	twin := exportTo(t, fs, cohort, "out.sav", WriterOptions{})
	flat := exportTo(t, fs, cohort, "flat.sav", WriterOptions{Uncompressed: true})

	if got := string(zsav[:4]); got != magicZSAV {
		t.Fatalf("a .zsav target wrote magic %q, want %q", got, magicZSAV)
	}
	if got := string(twin[:4]); got != magicSAV {
		t.Fatalf("a .sav target wrote magic %q, want %q", got, magicSAV)
	}
	d, err := parseDictionary(zsav)
	if err != nil {
		t.Fatalf("the ZSAV dictionary does not parse: %v", err)
	}
	if d.header.compression != compressionZSAV {
		t.Fatalf("header compression = %d, want %d", d.header.compression, compressionZSAV)
	}

	if !bytes.Equal(flatCases(t, zsav), flatCases(t, twin)) {
		t.Error("the ZSAV file's flat cases differ from its bytecode twin's")
	}
	if !bytes.Equal(flatCases(t, zsav), flatCases(t, flat)) {
		t.Error("the ZSAV file's flat cases differ from its uncompressed twin's")
	}
	zh, zr := savRows(t, zsav)
	th, tr := savRows(t, twin)
	if !equalStrings(zh, th) || len(zr) != len(tr) {
		t.Fatalf("ZSAV header/rows %v/%d differ from the twin's %v/%d", zh, len(zr), th, len(tr))
	}
	for i := range zr {
		if !equalStrings(zr[i], tr[i]) {
			t.Errorf("row %d: ZSAV %v, twin %v", i, zr[i], tr[i])
		}
	}
	if !bytes.Equal(reimport(t, zsav), reimport(t, twin)) {
		t.Error("the re-imported ZSAV cohort differs from the re-imported bytecode twin")
	}
}

// TestPackZSAV_IndexIsValid checks the block index the writer emits, at the
// pinned block size, over a stream long enough to need three blocks.
//
// Every entry is read back through the reader's own validating index parse,
// then checked again here against what the writer was given: the blocks cut
// at 0x3ff000, tile both coordinate spaces from the ZHEADER, inflate to the
// original stream, and each recompresses — in this process, at level 6 — to
// exactly the bytes stored. That last check pins the LEVEL without pinning a
// byte the toolchain may move.
func TestPackZSAV_IndexIsValid(t *testing.T) {
	t.Parallel()

	const dictLen = 1234 // a stand-in dictionary: the data section's offset
	stream := make([]byte, 2*zsavConventionalBlockSize+4097)
	rng := rand.New(rand.NewSource(680))
	for i := range stream {
		// Compressible but not trivial, so blocks are small and differ.
		if i%64 == 0 {
			stream[i] = byte(rng.Intn(256))
		} else {
			stream[i] = byte(i / 4096)
		}
	}
	bo := binary.LittleEndian
	section, err := packZSAV(stream, dictLen, 100, bo)
	if err != nil {
		t.Fatalf("packZSAV: %v", err)
	}
	file := append(make([]byte, dictLen), section...)

	d := &dictionary{byteOrder: bo, dataOffset: dictLen}
	idx, err := readZSAVIndex(d, file)
	if err != nil {
		t.Fatalf("the reader refuses the emitted index: %v", err)
	}
	if idx.blockSize != 0x3ff000 {
		t.Errorf("block size = %#x, want the pinned 0x3ff000", idx.blockSize)
	}
	if len(idx.blocks) != 3 {
		t.Fatalf("blocks = %d, want 3 for a %d-byte stream", len(idx.blocks), len(stream))
	}
	if idx.zheaderOfs != dictLen {
		t.Errorf("zheader_ofs = %d, want %d", idx.zheaderOfs, dictLen)
	}
	if bias := int64(bo.Uint64(file[idx.ztrailerOfs:])); bias != -100 {
		t.Errorf("trailer bias = %d, want -100 (the header bias negated)", bias)
	}
	for i, b := range idx.blocks {
		wantSize := int32(zsavConventionalBlockSize)
		if i == len(idx.blocks)-1 {
			wantSize = int32(len(stream) - 2*zsavConventionalBlockSize)
		}
		if b.uncompressedSize != wantSize {
			t.Errorf("block %d uncompressed size = %d, want %d", i+1, b.uncompressedSize, wantSize)
		}
		if want := int64(dictLen) + int64(i)*zsavConventionalBlockSize; b.uncompressedOfs != want {
			t.Errorf("block %d uncompressed offset = %d, want %d", i+1, b.uncompressedOfs, want)
		}
		stored := file[b.compressedOfs : b.compressedOfs+int64(b.compressedSize)]
		start := int(b.uncompressedOfs - dictLen)
		var re bytes.Buffer
		zw, _ := zlib.NewWriterLevel(&re, 6)
		_, _ = zw.Write(stream[start : start+int(b.uncompressedSize)])
		_ = zw.Close()
		if !bytes.Equal(stored, re.Bytes()) {
			t.Errorf("block %d is not the level-6 compression of its own chunk", i+1)
		}
		// Each block is an independent zlib stream.
		zr, err := zlib.NewReader(bytes.NewReader(stored))
		if err != nil {
			t.Fatalf("block %d is not a zlib stream: %v", i+1, err)
		}
		if _, err := io.ReadAll(zr); err != nil {
			t.Fatalf("block %d does not inflate alone: %v", i+1, err)
		}
	}
	got, err := idx.inflate(file)
	if err != nil {
		t.Fatalf("inflate: %v", err)
	}
	if !bytes.Equal(got, stream) {
		t.Error("the blocks inflate to something other than the stream they were cut from")
	}
}

// TestPackZSAV_EmptyStreamIsAValidIndex: a stream with no bytes cuts no
// blocks, and the reader accepts the zero-block index it describes. The
// writer never reaches this (a finished bytecode stream holds at least its
// end-of-file command), but the packager's index must stay valid at the edge.
func TestPackZSAV_EmptyStreamIsAValidIndex(t *testing.T) {
	t.Parallel()

	section, err := packZSAV(nil, 0, 100, binary.LittleEndian)
	if err != nil {
		t.Fatalf("packZSAV: %v", err)
	}
	idx, err := readZSAVIndex(&dictionary{byteOrder: binary.LittleEndian}, section)
	if err != nil {
		t.Fatalf("the reader refuses the empty index: %v", err)
	}
	if len(idx.blocks) != 0 {
		t.Errorf("blocks = %d, want 0", len(idx.blocks))
	}
}

// TestWriter_ZSAVMultiBlockRoundTrip drives the ENCODER past one block: a
// cohort of non-integer doubles (every element a verbatim escape) long
// enough that its bytecode stream needs two zlib blocks, written as ZSAV and
// as bytecode, must read back to the same flat cases.
func TestWriter_ZSAVMultiBlockRoundTrip(t *testing.T) {
	t.Parallel()

	s := &encoding.Schema{Fields: []encoding.Field{
		{Name: "A", Type: encoding.FieldTypeF64},
		{Name: "B", Type: encoding.FieldTypeF64},
		{Name: "C", Type: encoding.FieldTypeF64},
		{Name: "D", Type: encoding.FieldTypeF64},
	}}
	// 4 elements x 9 bytes (command + payload) per case, so the stream
	// passes one 0x3ff000 block at ~116.5k cases.
	const n = 120_000
	run := func(opts WriterOptions) []byte {
		plan := planFor(t, s, opts)
		enc, err := NewDataEncoder(plan, s)
		if err != nil {
			t.Fatalf("NewDataEncoder: %v", err)
		}
		c := NewCase(s)
		for i := 0; i < n; i++ {
			for j := range c {
				c[j] = CaseValue{Num: float64(i) + float64(j+1)/8}
			}
			if err := enc.WriteCase(c); err != nil {
				t.Fatalf("WriteCase %d: %v", i, err)
			}
		}
		data, err := enc.Finish()
		if err != nil {
			t.Fatalf("Finish: %v", err)
		}
		return joinSections(plan.Bytes, data)
	}
	zsav := run(WriterOptions{Compression: CompressionModeZSAV})
	twin := run(WriterOptions{})

	d, err := parseDictionary(zsav)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	idx, err := readZSAVIndex(d, zsav)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if len(idx.blocks) < 2 {
		t.Fatalf("blocks = %d, want at least 2 — the case is not the one being tested", len(idx.blocks))
	}
	if !bytes.Equal(flatCases(t, zsav), flatCases(t, twin)) {
		t.Error("the multi-block ZSAV reads back different cases from its bytecode twin")
	}
}

// TestWriter_CompressionRefusalPredictParity: an unknown --compression
// spelling is refused by `pulse export predict` (ValidateCohort) and by the
// export (WriteCohort) with the same code, because both resolve it in
// planCohort before anything is opened. A valid ZSAV choice is accepted by
// both.
func TestWriter_CompressionRefusalPredictParity(t *testing.T) {
	t.Parallel()

	fs, cohort, _ := importFixture(t, richSpec())
	src := pio.CohortSource{FS: fs, Path: cohort}

	bad := WriterOptions{Compression: "lz4"}
	_, perr1 := NewWriterToBuffer(bad).ValidateCohort(context.Background(), src)
	_, rerr := NewWriterToBuffer(bad).WriteCohort(context.Background(), src)
	if p, r := codeOf(t, perr1), codeOf(t, rerr); p != perr.PULSE_SPSS_COMPRESSION_INVALID || p != r {
		t.Errorf("predict %s, runtime %s, want both PULSE_SPSS_COMPRESSION_INVALID", p, r)
	}

	good := WriterOptions{Compression: CompressionModeZSAV}
	if _, err := NewWriterToBuffer(good).ValidateCohort(context.Background(), src); err != nil {
		t.Errorf("predict refused ZSAV: %v", err)
	}
	if _, err := NewWriterToBuffer(good).WriteCohort(context.Background(), src); err != nil {
		t.Errorf("export refused ZSAV: %v", err)
	}
}

// TestConvert_ZSAVSourceToZSAV: `pulse convert survey.zsav out.zsav` writes
// a ZSAV, carrying the source through exactly as a `.sav` convert does — it
// re-imports to the cohort the bytecode-target convert does.
func TestConvert_ZSAVSourceToZSAV(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	if err := afero.WriteFile(fs, "survey.zsav", build(t, compressed(richSpec(), spsstest.CompressionZSAV)), 0o644); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	zsav, _ := convertSav(t, fs, "survey.zsav", "out.zsav", WriterOptions{})
	twin, _ := convertSav(t, fs, "survey.zsav", "out.sav", WriterOptions{})

	if got := string(zsav[:4]); got != magicZSAV {
		t.Fatalf("convert to .zsav wrote magic %q, want %q", got, magicZSAV)
	}
	if !bytes.Equal(reimport(t, zsav), reimport(t, twin)) {
		t.Error("the converted ZSAV re-imports differently from the bytecode convert of the same source")
	}
}
