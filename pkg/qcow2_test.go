package imgbuild

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractQCOW2StandardAndCompressed(t *testing.T) {
	dir := t.TempDir()
	const (
		qcow2Magic          = 0x514649fb
		qcow2FlagCompressed = uint64(1) << 62
		clusterBits         = 12 // 4096-byte clusters
		clusterSize         = 1 << clusterBits
		virtualSize         = 3 * clusterSize // 0=uncompressed, 1=sparse zero, 2=deflate compressed
	)

	cluster0 := bytes.Repeat([]byte("A"), clusterSize)
	cluster2 := bytes.Repeat([]byte("Z"), clusterSize)

	var compCluster2 bytes.Buffer
	fw, _ := flate.NewWriter(&compCluster2, flate.DefaultCompression)
	_, _ = fw.Write(cluster2)
	_ = fw.Close()

	// Layout:
	// cluster 0 (offset 0): header
	// cluster 1 (offset 4096): L1 table
	// cluster 2 (offset 8192): L2 table
	// cluster 3 (offset 12288): uncompressed cluster0
	// cluster 4 (offset 16384): compressed cluster2
	img := make([]byte, 5*clusterSize)

	// Header
	binary.BigEndian.PutUint32(img[0:4], qcow2Magic)
	binary.BigEndian.PutUint32(img[4:8], 3) // version 3
	binary.BigEndian.PutUint32(img[20:24], clusterBits)
	binary.BigEndian.PutUint64(img[24:32], virtualSize)
	binary.BigEndian.PutUint32(img[36:40], 1)             // L1 size = 1
	binary.BigEndian.PutUint64(img[40:48], 1*clusterSize) // L1 offset
	binary.BigEndian.PutUint32(img[100:104], 104)

	// L1[0] -> L2 table at offset 2*clusterSize
	binary.BigEndian.PutUint64(img[1*clusterSize:1*clusterSize+8], 2*clusterSize)

	// L2[0] -> uncompressed cluster0 at 3*clusterSize
	binary.BigEndian.PutUint64(img[2*clusterSize:2*clusterSize+8], 3*clusterSize)
	// L2[1] -> 0 (sparse)
	// L2[2] -> compressed cluster2 at 4*clusterSize
	csizeShift := uint(62 - (clusterBits - 8))
	nbSectors := uint64((compCluster2.Len()+511)/512) - 1
	compDesc := qcow2FlagCompressed | (nbSectors << csizeShift) | (4 * clusterSize)
	binary.BigEndian.PutUint64(img[2*clusterSize+16:2*clusterSize+24], compDesc)

	copy(img[3*clusterSize:], cluster0)
	copy(img[4*clusterSize:], compCluster2.Bytes())

	qcowPath := filepath.Join(dir, "test.qcow2")
	rawPath := filepath.Join(dir, "out.raw")
	if err := os.WriteFile(qcowPath, img, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ExtractQCOW2(qcowPath, rawPath); err != nil {
		t.Fatalf("ExtractQCOW2 failed: %v", err)
	}

	got, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != virtualSize {
		t.Fatalf("output size = %d, want %d", len(got), virtualSize)
	}
	if !bytes.Equal(got[:clusterSize], cluster0) {
		t.Errorf("cluster 0 mismatch")
	}
	if !bytes.Equal(got[clusterSize:2*clusterSize], make([]byte, clusterSize)) {
		t.Errorf("cluster 1 expected all zeros")
	}
	if !bytes.Equal(got[2*clusterSize:3*clusterSize], cluster2) {
		t.Errorf("cluster 2 (compressed) mismatch")
	}
}
