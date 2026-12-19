package imgbuild

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	qcow2Magic = 0x514649fb // "QFI\xfb"

	qcow2FlagCompressed = uint64(1) << 62
	qcow2FlagZero       = uint64(1) << 0
	qcow2OffsetMask     = uint64(0x00fffffffffffe00)
	qcow2IncompatZstd   = uint64(1) << 3 // incompatible feature bit for non-zlib compression
)

type qcow2Header struct {
	Version               uint32
	BackingFileOffset     uint64
	BackingFileSize       uint32
	ClusterBits           uint32
	Size                  uint64
	CryptMethod           uint32
	L1Size                uint32
	L1TableOffset         uint64
	RefcountTableOffset   uint64
	RefcountTableClusters uint32
	NbSnapshots           uint32
	SnapshotsOffset       uint64
	IncompatibleFeatures  uint64
	CompatibleFeatures    uint64
	AutoclearFeatures     uint64
	RefcountOrder         uint32
	HeaderLength          uint32
	CompressionType       uint8
}

// ExtractQCOW2 converts a standalone QCOW2 v2/v3 image (uncompressed or zlib/deflate-compressed,
// without external backing files or encryption) into a sparse raw disk image at dstPath.
func ExtractQCOW2(srcPath, dstPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open qcow2 %s: %w", srcPath, err)
	}
	defer f.Close()

	hdr, err := readQCOW2Header(f)
	if err != nil {
		return fmt.Errorf("parse qcow2 header %s: %w", srcPath, err)
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".imgbuild-qcow2-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	// Pre-size sparse output file to the virtual disk size.
	if err := tmp.Truncate(int64(hdr.Size)); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("truncate raw image to %d bytes: %w", hdr.Size, err)
	}

	if err := decodeQCOW2Clusters(f, tmp, hdr); err != nil {
		_ = tmp.Close()
		return err
	}

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readQCOW2Header(r io.ReaderAt) (qcow2Header, error) {
	var raw [112]byte
	n, err := r.ReadAt(raw[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return qcow2Header{}, err
	}
	if n < 72 {
		return qcow2Header{}, errors.New("file too small to be a qcow2 image")
	}

	magic := binary.BigEndian.Uint32(raw[0:4])
	if magic != qcow2Magic {
		return qcow2Header{}, fmt.Errorf("invalid qcow2 magic 0x%08x", magic)
	}

	hdr := qcow2Header{
		Version:               binary.BigEndian.Uint32(raw[4:8]),
		BackingFileOffset:     binary.BigEndian.Uint64(raw[8:16]),
		BackingFileSize:       binary.BigEndian.Uint32(raw[16:20]),
		ClusterBits:           binary.BigEndian.Uint32(raw[20:24]),
		Size:                  binary.BigEndian.Uint64(raw[24:32]),
		CryptMethod:           binary.BigEndian.Uint32(raw[32:36]),
		L1Size:                binary.BigEndian.Uint32(raw[36:40]),
		L1TableOffset:         binary.BigEndian.Uint64(raw[40:48]),
		RefcountTableOffset:   binary.BigEndian.Uint64(raw[48:56]),
		RefcountTableClusters: binary.BigEndian.Uint32(raw[56:60]),
		NbSnapshots:           binary.BigEndian.Uint32(raw[60:64]),
		SnapshotsOffset:       binary.BigEndian.Uint64(raw[64:72]),
	}

	if hdr.Version != 2 && hdr.Version != 3 {
		return qcow2Header{}, fmt.Errorf("unsupported qcow2 version %d", hdr.Version)
	}
	if hdr.Version >= 3 && n >= 104 {
		hdr.IncompatibleFeatures = binary.BigEndian.Uint64(raw[72:80])
		hdr.CompatibleFeatures = binary.BigEndian.Uint64(raw[80:88])
		hdr.AutoclearFeatures = binary.BigEndian.Uint64(raw[88:96])
		hdr.RefcountOrder = binary.BigEndian.Uint32(raw[96:100])
		hdr.HeaderLength = binary.BigEndian.Uint32(raw[100:104])
		if hdr.HeaderLength >= 105 && n >= 105 {
			hdr.CompressionType = raw[104]
		}
	}

	if hdr.BackingFileOffset != 0 && hdr.BackingFileSize != 0 {
		return qcow2Header{}, errors.New("qcow2 images with external backing files are not supported")
	}
	if hdr.CryptMethod != 0 {
		return qcow2Header{}, errors.New("encrypted qcow2 images are not supported")
	}
	if hdr.ClusterBits < 9 || hdr.ClusterBits > 21 {
		return qcow2Header{}, fmt.Errorf("unsupported qcow2 cluster_bits %d", hdr.ClusterBits)
	}
	// Bit 3 (compression type) is supported only when compression_type == 0 (zlib/deflate).
	if hdr.IncompatibleFeatures&qcow2IncompatZstd != 0 && hdr.CompressionType != 0 {
		return qcow2Header{}, fmt.Errorf("unsupported qcow2 compression type %d (only zlib/deflate is built-in; set source.unarchive_cmd with qemu-img)", hdr.CompressionType)
	}
	// Extended L2 entries (bit 4) use 128-bit L2 entries; reject cleanly if encountered.
	if hdr.IncompatibleFeatures&(uint64(1)<<4) != 0 {
		return qcow2Header{}, errors.New("qcow2 extended L2 entries are not supported; set source.unarchive_cmd with qemu-img")
	}

	return hdr, nil
}

func decodeQCOW2Clusters(src io.ReaderAt, dst *os.File, hdr qcow2Header) error {
	clusterSize := uint64(1) << hdr.ClusterBits
	l2Entries := clusterSize / 8 // 8 bytes per standard L2 entry

	// Read L1 table.
	l1Bytes := make([]byte, uint64(hdr.L1Size)*8)
	if _, err := src.ReadAt(l1Bytes, int64(hdr.L1TableOffset)); err != nil {
		return fmt.Errorf("read qcow2 L1 table: %w", err)
	}

	l2Buf := make([]byte, clusterSize)
	clusterBuf := make([]byte, clusterSize)
	csizeShift := uint(62 - (hdr.ClusterBits - 8))
	csizeMask := (uint64(1) << (hdr.ClusterBits - 8)) - 1
	coffsetMask := (uint64(1) << csizeShift) - 1

	for l1Idx := uint64(0); l1Idx < uint64(hdr.L1Size); l1Idx++ {
		l1Entry := binary.BigEndian.Uint64(l1Bytes[l1Idx*8 : (l1Idx+1)*8])
		l2Offset := l1Entry & qcow2OffsetMask
		if l2Offset == 0 {
			// Entire L2 table unallocated -> remains sparse zero in dst.
			continue
		}

		if _, err := src.ReadAt(l2Buf, int64(l2Offset)); err != nil {
			return fmt.Errorf("read qcow2 L2 table at 0x%x: %w", l2Offset, err)
		}

		for l2Idx := uint64(0); l2Idx < l2Entries; l2Idx++ {
			guestOffset := (l1Idx*l2Entries + l2Idx) * clusterSize
			if guestOffset >= hdr.Size {
				break
			}

			l2Entry := binary.BigEndian.Uint64(l2Buf[l2Idx*8 : (l2Idx+1)*8])
			if l2Entry == 0 {
				continue
			}

			writeLen := clusterSize
			if guestOffset+writeLen > hdr.Size {
				writeLen = hdr.Size - guestOffset
			}

			if l2Entry&qcow2FlagCompressed != 0 {
				// Compressed cluster descriptor (QCOW2 spec):
				// lower csizeShift bits = host byte offset;
				// next (clusterBits-8) bits = number of additional 512-byte sectors minus 1.
				compOffset := l2Entry & coffsetMask
				nbSectors := ((l2Entry >> csizeShift) & csizeMask) + 1
				// Read up to (nbSectors*512) aligned to sector boundary.
				readLen := nbSectors*512 - (compOffset & 511)
				if readLen < 512 {
					readLen = nbSectors * 512
				}
				compBuf := make([]byte, readLen)
				n, err := src.ReadAt(compBuf, int64(compOffset))
				if err != nil && !errors.Is(err, io.EOF) {
					return fmt.Errorf("read compressed cluster at 0x%x: %w", compOffset, err)
				}

				fr := flate.NewReader(bytes.NewReader(compBuf[:n]))
				decoded, err := io.ReadAll(io.LimitReader(fr, int64(clusterSize)))
				_ = fr.Close()
				if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
					return fmt.Errorf("decompress cluster at guest 0x%x: %w", guestOffset, err)
				}
				if uint64(len(decoded)) > writeLen {
					decoded = decoded[:writeLen]
				}
				if _, err := dst.WriteAt(decoded, int64(guestOffset)); err != nil {
					return fmt.Errorf("write decompressed cluster at 0x%x: %w", guestOffset, err)
				}
				continue
			}

			if l2Entry&qcow2FlagZero != 0 {
				// Explicit zero cluster -> already zero in sparse output file.
				continue
			}

			hostOffset := l2Entry & qcow2OffsetMask
			if hostOffset == 0 {
				continue
			}

			n, err := src.ReadAt(clusterBuf[:writeLen], int64(hostOffset))
			if err != nil && !errors.Is(err, io.EOF) {
				return fmt.Errorf("read cluster at 0x%x: %w", hostOffset, err)
			}
			if _, err := dst.WriteAt(clusterBuf[:n], int64(guestOffset)); err != nil {
				return fmt.Errorf("write cluster at 0x%x: %w", guestOffset, err)
			}
		}
	}

	return nil
}
