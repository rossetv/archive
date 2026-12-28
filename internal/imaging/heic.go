package imaging

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"os"
	"syscall"

	"github.com/gen2brain/heic"

	"github.com/rossetv/archive/internal/limits"
)

// ErrHEIC is the ErrBroken of a HEIC file: what is in it, and not the reading of
// it, is why it cannot be decoded, so another try will not help.
var ErrHEIC = fmt.Errorf("%w: heic", ErrBroken)

func heicConfig(f *os.File) (cfg image.Config, err error) {
	err = readHEIC(f, func(file, moov []byte) (err error) {
		// Of a sequence the size stands in its moov box alone, wherever that is.
		if moov != nil {
			file = moov
		}
		cfg, err = heic.DecodeConfig(bytes.NewReader(file))
		return err
	})
	return cfg, err
}

func heicDecode(f *os.File) (img image.Image, err error) {
	var p3 bool
	err = readHEIC(f, func(file, _ []byte) (err error) {
		p3 = isDisplayP3(file)
		img, err = heic.Decode(bytes.NewReader(file))
		return err
	})
	if rgb, ok := img.(*image.NRGBA); ok && p3 {
		p3ToSRGB(rgb)
	}
	return img, err
}

// readHEIC runs decode on the first picture of f, within the memory of one.
func readHEIC(f *os.File, decode func(file, moov []byte) error) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 || info.Size() > limits.MaxHEICBytes {
		return ErrHEIC
	}
	// Not on the heap, so that it is given back at once.
	file, err := syscall.Mmap(-1, 0, int(info.Size()), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Munmap(file) }()
	if _, err := io.ReadFull(f, file); err != nil {
		return err
	}
	moov := firstPicture(file)
	if err := withinMemory(func() error { return decode(file, moov) }); err != nil {
		return fmt.Errorf("%w: %v", ErrHEIC, err)
	}
	return nil
}

// firstPicture changes a HEIC file, in memory, to hold its first picture alone, the one
// that is shown. Where the file names a main picture, its sequence is hidden;
// else the sequence is cut to one sample, and its moov box returned.
func firstPicture(file []byte) (moov []byte) {
	named := false
	eachBox(file, func(typ, _, body []byte) {
		if string(typ) == "meta" && len(body) > 4 {
			eachBox(body[4:], func(typ, _, _ []byte) { named = named || string(typ) == "pitm" })
		}
	})
	eachBox(file, func(typ, box, body []byte) {
		switch {
		case string(typ) != "moov":
		case named:
			copy(typ, "free")
		default:
			moov = box
			firstSample(body)
		}
	})
	return moov
}

// firstSample cuts the tables of every track below b to their first entry.
func firstSample(b []byte) {
	eachBox(b, func(typ, _, body []byte) {
		count := 4 // where the table's length stands
		switch string(typ) {
		case "trak", "mdia", "minf", "stbl":
			firstSample(body)
			return
		case "stsz":
			count = 8
		case "stco", "co64", "stsc", "stts":
		default:
			return
		}
		if len(body) >= count+4 {
			n := body[count : count+4]
			binary.BigEndian.PutUint32(n, min(binary.BigEndian.Uint32(n), 1))
			if string(typ) == "stts" { // durations: not used
				clear(n)
			}
		}
	})
}

// eachBox gives the boxes that follow each other in b: the type, the whole box
// and what is in it.
func eachBox(b []byte, do func(typ, box, body []byte)) {
	for len(b) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		switch {
		case size == 0:
			size = uint64(len(b))
		case size == 1 && len(b) >= 16:
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < head || size > uint64(len(b)) {
			return
		}
		do(b[4:8], b[:size], b[head:size])
		b = b[size:]
	}
}
