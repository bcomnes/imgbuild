package imgbuild_test

import (
	"fmt"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

func ExampleParseSize() {
	bytes, err := imgbuild.ParseSize("4G")
	if err != nil {
		panic(err)
	}
	fmt.Println(bytes)
	// Output: 4294967296
}

func ExampleValidate() {
	cfg := &imgbuild.Config{
		Source: imgbuild.SourceConfig{
			URLs:         []string{"https://example.com/os.img.xz"},
			ChecksumType: "none",
		},
		Image: imgbuild.ImageConfig{
			Path: "custom.img",
			Partitions: []imgbuild.Partition{
				{Index: 1, Mountpoint: "/boot/firmware"},
				{Index: 2, Mountpoint: "/"},
			},
		},
	}
	fmt.Println(imgbuild.Validate(cfg))
	// Output: <nil>
}
