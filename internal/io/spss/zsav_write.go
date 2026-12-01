package spss

// ZSAV emission: the zlib-blocked data section a `.zsav` carries, written
// for compression flag 2.
//
// # Two layers, exactly as the reader peels them
//
// The zlib blocks do NOT hold case data. They hold the bytecode command
// stream — the exact bytes [bytecodeWriter] emits in the clear for a flag-1
// file — cut into fixed-size pieces and deflated one piece at a time. So
// [DataEncoder] builds the bytecode stream for a ZSAV file exactly as it does
// for a bytecode one, and [packZSAV] only repackages it: cut, compress, then
// write the index describing what was cut where. The inner bytes of a ZSAV
// and of its bytecode twin are therefore literally identical, which is what
// makes "write ZSAV, read it back equal to the bytecode twin" a property of
// the code rather than an argument about it.
//
// This is the production promotion of the test-only emitter in
// internal/spsstest/zsav.go. That emitter stays where it is: it is the
// INDEPENDENT oracle the reader's tests are built from, and a fixture
// generator that called the production writer would grade the writer against
// itself.
//
// # The index
//
// A 24-byte ZHEADER opens the data section (its own offset, the trailer's
// offset, the trailer's length), the compressed blocks follow, and the
// ZTRAILER closes the file: a 24-byte head (the bias negated, a reserved
// zero, the uncompressed block size, the block count) plus one 24-byte entry
// per block giving that block's offset and size in BOTH coordinate spaces.
// Every number is computed from what was actually emitted — the entries are
// built from the byte counts the compressor returned — so the index cannot
// disagree with the blocks it describes. [readZSAVIndex] checks every one of
// them on the way back in.
//
// # Pinned, so the toolchain cannot move it
//
// The deflate level is [zsavCompressionLevel] (6), a NUMBER rather than
// zlib.DefaultCompression, whose meaning the standard library is free to
// change. The block size is [zsavConventionalBlockSize] (0x3ff000), the value
// every writer of the format uses. Neither is a knob. The compressed BYTES are
// still not a contract — compress/flate's output may change between Go
// releases — so nothing pins them; tests check the round trip and the index.

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"math"
	"strconv"

	"github.com/frankbardon/pulse/errors"
)

// zsavCompressionLevel is the deflate level every emitted ZSAV block is
// compressed at. See the file comment for why it is a number.
const zsavCompressionLevel = 6

// packZSAV wraps a complete bytecode command stream into a ZSAV data section:
// ZHEADER, the zlib blocks, ZTRAILER.
//
// zheaderOfs is the absolute file offset the data section starts at — the
// length of the dictionary it follows — which is both the ZHEADER's own
// recorded position and the origin of the uncompressed offset series. bias
// is the header's compression bias; the trailer carries its negation.
func packZSAV(stream []byte, zheaderOfs int64, bias float64, bo binary.ByteOrder) ([]byte, error) {
	blocks, err := compressZSAVBlocks(stream, zsavConventionalBlockSize, zheaderOfs)
	if err != nil {
		return nil, err
	}

	var compressedTotal int64
	for _, b := range blocks {
		compressedTotal += int64(b.compressedSize)
	}
	ztrailerOfs := zheaderOfs + zheaderSize + compressedTotal
	ztrailerLen := int64(ztrailerHeadSize + len(blocks)*ztrailerEntrySize)

	out := make([]byte, 0, zheaderSize+int(compressedTotal)+int(ztrailerLen))
	out = appendU64(bo, out, uint64(zheaderOfs))
	out = appendU64(bo, out, uint64(ztrailerOfs))
	out = appendU64(bo, out, uint64(ztrailerLen))
	for _, b := range blocks {
		out = append(out, b.compressed...)
	}

	// ZTRAILER head. The leading int64 is the bias NEGATED, as PSPP writes
	// it; the reader deliberately reads past it (see zsav.go), so this is
	// convention, not a value anything depends on. A bias that does not
	// fit an int64 cannot be written as one at all: it is the same
	// unusable-bias refusal NewDataEncoder raises, reached only by a
	// hand-built plan.
	negBias := -math.Trunc(bias)
	if math.IsNaN(negBias) || negBias < math.MinInt64 || negBias >= math.MaxInt64 {
		return nil, errors.NewCodedError(errors.PULSE_SPSS_COMPRESSION_INVALID,
			"spss: the ZSAV trailer records the compression bias as an integer, and "+
				strconv.FormatFloat(bias, 'g', -1, 64)+" is not one it can hold")
	}
	out = appendU64(bo, out, uint64(int64(negBias)))
	out = appendU64(bo, out, 0) // reserved
	out = appendU32(bo, out, uint32(int32(zsavConventionalBlockSize)))
	out = appendU32(bo, out, uint32(int32(len(blocks))))
	for _, b := range blocks {
		out = appendU64(bo, out, uint64(b.uncompressedOfs))
		out = appendU64(bo, out, uint64(b.compressedOfs))
		out = appendU32(bo, out, uint32(b.uncompressedSize))
		out = appendU32(bo, out, uint32(b.compressedSize))
	}
	return out, nil
}

// zsavWriteBlock is one emitted block: its index entry plus the bytes.
type zsavWriteBlock struct {
	zsavBlock
	compressed []byte
}

// compressZSAVBlocks cuts stream into blockSize pieces and deflates each one
// as an INDEPENDENT zlib stream, filling in both offset series as it goes.
//
// The uncompressed offsets are measured from zheaderOfs, not from zero: the
// format defines them as the offsets the blocks WOULD have in an equivalent
// file that was not compressed, and in such a file the data section still
// starts where the dictionary left off.
func compressZSAVBlocks(stream []byte, blockSize int, zheaderOfs int64) ([]zsavWriteBlock, error) {
	if blockSize <= 0 {
		return nil, errors.NewCodedError(errors.PULSE_SPSS_ZSAV_INVALID,
			"spss: ZSAV block size "+strconv.Itoa(blockSize)+" is not positive")
	}

	uncompressedOfs := zheaderOfs
	compressedOfs := zheaderOfs + zheaderSize

	var blocks []zsavWriteBlock
	for start := 0; start < len(stream); start += blockSize {
		end := min(start+blockSize, len(stream))
		chunk := stream[start:end]

		var buf bytes.Buffer
		zw, err := zlib.NewWriterLevel(&buf, zsavCompressionLevel)
		if err != nil {
			return nil, errors.NewCodedError(errors.DATA_FILE,
				"spss: opening a zlib writer at level "+strconv.Itoa(zsavCompressionLevel)+": "+err.Error())
		}
		if _, err := zw.Write(chunk); err != nil {
			return nil, errors.NewCodedError(errors.DATA_FILE,
				"spss: compressing ZSAV block "+strconv.Itoa(len(blocks)+1)+": "+err.Error())
		}
		if err := zw.Close(); err != nil {
			return nil, errors.NewCodedError(errors.DATA_FILE,
				"spss: closing ZSAV block "+strconv.Itoa(len(blocks)+1)+": "+err.Error())
		}

		blocks = append(blocks, zsavWriteBlock{
			zsavBlock: zsavBlock{
				uncompressedOfs:  uncompressedOfs,
				compressedOfs:    compressedOfs,
				uncompressedSize: int32(len(chunk)),
				compressedSize:   int32(buf.Len()),
			},
			compressed: buf.Bytes(),
		})
		uncompressedOfs += int64(len(chunk))
		compressedOfs += int64(buf.Len())
	}
	return blocks, nil
}

// appendU64 and appendU32 append one integer in the file's byte order.
// binary.ByteOrder has no Append form, and the order comes from the parsed
// dictionary rather than being assumed.
func appendU64(bo binary.ByteOrder, out []byte, v uint64) []byte {
	var b [8]byte
	bo.PutUint64(b[:], v)
	return append(out, b[:]...)
}

func appendU32(bo binary.ByteOrder, out []byte, v uint32) []byte {
	var b [4]byte
	bo.PutUint32(b[:], v)
	return append(out, b[:]...)
}
