package spice

import (
	"math/rand/v2"
	"testing"
)

func liveCacheBytes(d *display) int {
	total := 0
	for _, entry := range d.images {
		if entry != nil {
			total += entry.size()
		}
	}
	return total
}

func assertCacheInvariants(t *testing.T, d *display, context string) {
	t.Helper()
	want := liveCacheBytes(d)
	if d.cacheBytes != want {
		t.Fatalf("%s: cacheBytes = %d, want live sum %d", context, d.cacheBytes, want)
	}
	if d.cacheBytes < 0 || d.cacheBytes > maxCacheBytes {
		t.Fatalf("%s: cacheBytes = %d out of [0, %d]", context, d.cacheBytes, maxCacheBytes)
	}
	if len(d.images) > maxCacheEntries {
		t.Fatalf("%s: len(images) = %d exceeds maxCacheEntries %d", context, len(d.images), maxCacheEntries)
	}
	for id, entry := range d.images {
		if entry == nil {
			t.Fatalf("%s: nil cache entry stored for id %d", context, id)
		}
	}
}

func buildBitmapImageMsg(id uint64, flags uint8, w, h int, fillByte byte) []byte {
	// Place image descriptor at offset 4 (offset 0 is treated as null pointer).
	buf := make([]byte, 4)
	buf = le64(buf, id)
	buf = append(buf, imageTypeBitmap, flags)
	buf = le32(buf, uint32(w))
	buf = le32(buf, uint32(h))
	buf = append(buf, bitmapFormat32Bit, bitmapFlagTopDown)
	buf = le32(buf, uint32(w))
	buf = le32(buf, uint32(h))
	buf = le32(buf, uint32(w*4))
	buf = le32(buf, 0) // null palette
	pix := make([]byte, w*h*4)
	for i := range pix {
		pix[i] = fillByte
	}
	return append(buf, pix...)
}

func buildMaskImageMsg(id uint64, flags uint8, w, h int, fillByte byte) []byte {
	stride := (w + 7) / 8
	buf := make([]byte, 4)
	buf = le64(buf, id)
	buf = append(buf, imageTypeBitmap, flags)
	buf = le32(buf, uint32(w))
	buf = le32(buf, uint32(h))
	buf = append(buf, bitmapFormat1BitLE, bitmapFlagTopDown)
	buf = le32(buf, uint32(w))
	buf = le32(buf, uint32(h))
	buf = le32(buf, uint32(stride))
	buf = le32(buf, 0) // null palette
	data := make([]byte, stride*h)
	for i := range data {
		data[i] = fillByte
	}
	return append(buf, data...)
}

func buildFromCacheMsg(id uint64) []byte {
	buf := make([]byte, 4)
	buf = le64(buf, id)
	buf = append(buf, imageTypeFromCache, 0)
	buf = le32(buf, 0)
	buf = le32(buf, 0)
	return buf
}

func TestImageCacheRepeatedUpdateDoesNotUnderflowOrBypassBudget(t *testing.T) {
	d := testDisplay()

	// Repeatedly updating the same ID must not double-subtract old.size()
	// or drive cacheBytes negative.
	const chunk = 16 << 20 // 16 MiB
	for i := 0; i < 6; i++ {
		d.storeCache(1, &cacheEntry{
			img: &decodedImage{Width: 1, Height: chunk / 4, Pix: make([]byte, chunk)},
		})
		assertCacheInvariants(t, d, "repeated storeCache update")
		if d.cacheBytes != chunk {
			t.Fatalf("iteration %d: cacheBytes = %d, want %d", i, d.cacheBytes, chunk)
		}
	}

	// Fill up to maxCacheBytes (4 * 16 MiB = 64 MiB), then verify a 5th entry is rejected.
	for id := uint64(2); id <= 4; id++ {
		d.storeCache(id, &cacheEntry{
			img: &decodedImage{Width: 1, Height: chunk / 4, Pix: make([]byte, chunk)},
		})
		assertCacheInvariants(t, d, "fill to budget")
	}
	if d.cacheBytes != maxCacheBytes {
		t.Fatalf("cacheBytes = %d, want %d", d.cacheBytes, maxCacheBytes)
	}

	d.storeCache(5, &cacheEntry{
		img: &decodedImage{Width: 1, Height: 1, Pix: make([]byte, 4)},
	})
	assertCacheInvariants(t, d, "over-budget insert")
	if _, ok := d.images[5]; ok {
		t.Fatal("over-budget entry 5 was unexpectedly cached")
	}
}

func TestImageCacheParseImageNoInPlaceMutationOrDrift(t *testing.T) {
	d := testDisplay()

	// Cache a 2x2 image (16 bytes) at ID 1.
	smallMsg := buildBitmapImageMsg(1, imageFlagCacheMe, 2, 2, 0x11)
	if _, err := d.parseImage(newMsgReader(smallMsg), 4, false); err != nil {
		t.Fatalf("parseImage small: %v", err)
	}
	assertCacheInvariants(t, d, "initial small image")
	if d.cacheBytes != 16 {
		t.Fatalf("cacheBytes = %d, want 16", d.cacheBytes)
	}

	// Update ID 1 via parseImage with a 4x4 image (64 bytes, CACHE_ME).
	medMsg := buildBitmapImageMsg(1, imageFlagCacheMe, 4, 4, 0x22)
	if _, err := d.parseImage(newMsgReader(medMsg), 4, false); err != nil {
		t.Fatalf("parseImage medium: %v", err)
	}
	assertCacheInvariants(t, d, "in-place size growth")
	if d.cacheBytes != 64 {
		t.Fatalf("cacheBytes = %d, want 64", d.cacheBytes)
	}

	// Shrink ID 1 back to 2x2 (16 bytes, CACHE_ME).
	if _, err := d.parseImage(newMsgReader(smallMsg), 4, false); err != nil {
		t.Fatalf("parseImage shrink: %v", err)
	}
	assertCacheInvariants(t, d, "in-place size shrink")
	if d.cacheBytes != 16 {
		t.Fatalf("cacheBytes = %d, want 16", d.cacheBytes)
	}

	// Fill remaining budget so only 32 bytes are free (total = maxCacheBytes - 32).
	filler := maxCacheBytes - 48
	d.storeCache(2, &cacheEntry{
		img: &decodedImage{Width: 1, Height: filler / 4, Pix: make([]byte, filler)},
	})
	assertCacheInvariants(t, d, "add filler")

	// Attempt to update ID 1 to 4x4 (64 bytes): net delta +48 exceeds 32 free bytes.
	// Must be rejected without mutating d.images[1] or changing d.cacheBytes.
	if _, err := d.parseImage(newMsgReader(medMsg), 4, false); err != nil {
		t.Fatalf("parseImage rejected update: %v", err)
	}
	assertCacheInvariants(t, d, "rejected oversized update")
	if d.images[1].img.Width != 2 || d.images[1].img.Height != 2 || d.images[1].img.Pix[0] != 0x11 {
		t.Fatalf("existing cached entry was mutated on rejected update: got %dx%d first=%#x",
			d.images[1].img.Width, d.images[1].img.Height, d.images[1].img.Pix[0])
	}

	// Cached lookup must still return the intact 2x2 image.
	ref, err := d.parseImage(newMsgReader(buildFromCacheMsg(1)), 4, false)
	if err != nil {
		t.Fatalf("lookup cached id 1: %v", err)
	}
	if ref.img.Width != 2 || ref.img.Height != 2 || ref.img.Pix[0] != 0x11 {
		t.Fatalf("cached lookup mismatch: got %dx%d first=%#x", ref.img.Width, ref.img.Height, ref.img.Pix[0])
	}
}

func TestImageCacheMaskPictureCoexistenceAndReplace(t *testing.T) {
	d := testDisplay()

	// Mask first, then picture with CACHE_ME: both forms remain cached.
	maskMsg := buildMaskImageMsg(7, imageFlagCacheMe, 8, 2, 0xff)
	if _, err := d.parseImage(newMsgReader(maskMsg), 4, true); err != nil {
		t.Fatalf("parseImage mask 7: %v", err)
	}
	assertCacheInvariants(t, d, "mask 7 cached")

	picMsg := buildBitmapImageMsg(7, imageFlagCacheMe, 2, 2, 0x33)
	if _, err := d.parseImage(newMsgReader(picMsg), 4, false); err != nil {
		t.Fatalf("parseImage pic 7: %v", err)
	}
	assertCacheInvariants(t, d, "pic 7 merged with mask 7")

	if _, err := d.parseImage(newMsgReader(buildFromCacheMsg(7)), 4, true); err != nil {
		t.Fatalf("cached mask 7 lost: %v", err)
	}
	if _, err := d.parseImage(newMsgReader(buildFromCacheMsg(7)), 4, false); err != nil {
		t.Fatalf("cached pic 7 lost: %v", err)
	}

	// Picture first, then mask with CACHE_ME: both forms remain cached.
	picMsg8 := buildBitmapImageMsg(8, imageFlagCacheMe, 2, 2, 0x44)
	if _, err := d.parseImage(newMsgReader(picMsg8), 4, false); err != nil {
		t.Fatalf("parseImage pic 8: %v", err)
	}
	maskMsg8 := buildMaskImageMsg(8, imageFlagCacheMe, 8, 2, 0xaa)
	if _, err := d.parseImage(newMsgReader(maskMsg8), 4, true); err != nil {
		t.Fatalf("parseImage mask 8: %v", err)
	}
	assertCacheInvariants(t, d, "mask 8 merged with pic 8")

	if _, err := d.parseImage(newMsgReader(buildFromCacheMsg(8)), 4, false); err != nil {
		t.Fatalf("cached pic 8 lost: %v", err)
	}
	if _, err := d.parseImage(newMsgReader(buildFromCacheMsg(8)), 4, true); err != nil {
		t.Fatalf("cached mask 8 lost: %v", err)
	}

	// CACHE_REPLACE_ME replaces the entry completely instead of carrying over stale mask bits.
	replaceMsg := buildBitmapImageMsg(7, imageFlagCacheReplaceMe, 3, 2, 0x55)
	if _, err := d.parseImage(newMsgReader(replaceMsg), 4, false); err != nil {
		t.Fatalf("parseImage replace 7: %v", err)
	}
	assertCacheInvariants(t, d, "replace 7")
	if d.images[7].maskBits != nil {
		t.Fatal("CACHE_REPLACE_ME retained stale maskBits")
	}
	if _, err := d.parseImage(newMsgReader(buildFromCacheMsg(7)), 4, true); err == nil {
		t.Fatal("expected mask lookup on replaced entry 7 to fail")
	}

	// Removing and clearing must bring cacheBytes back to exact live totals and 0.
	d.removeCache(7)
	assertCacheInvariants(t, d, "removeCache 7")
	d.removeCache(999) // non-existent
	assertCacheInvariants(t, d, "removeCache missing")
	d.clearImageCache()
	assertCacheInvariants(t, d, "clearImageCache")
	if d.cacheBytes != 0 || len(d.images) != 0 {
		t.Fatalf("after clear: cacheBytes=%d len=%d", d.cacheBytes, len(d.images))
	}
}

func TestImageCacheMaxEntriesAllowsExistingUpdateRejectsNew(t *testing.T) {
	d := testDisplay()
	for id := uint64(0); id < maxCacheEntries; id++ {
		d.storeCache(id, &cacheEntry{})
	}
	assertCacheInvariants(t, d, "filled to maxCacheEntries")

	// New ID must be rejected when at maxCacheEntries.
	d.storeCache(maxCacheEntries+1, &cacheEntry{
		img: &decodedImage{Width: 1, Height: 1, Pix: make([]byte, 4)},
	})
	assertCacheInvariants(t, d, "reject new at maxCacheEntries")
	if _, ok := d.images[maxCacheEntries+1]; ok {
		t.Fatal("new entry inserted beyond maxCacheEntries")
	}

	// Updating an existing ID at maxCacheEntries must still succeed and account bytes accurately.
	d.storeCache(0, &cacheEntry{
		img: &decodedImage{Width: 2, Height: 2, Pix: make([]byte, 16)},
	})
	assertCacheInvariants(t, d, "update existing at maxCacheEntries")
	if d.cacheBytes != 16 {
		t.Fatalf("cacheBytes = %d, want 16", d.cacheBytes)
	}
}

func TestImageCacheAccountingProperty(t *testing.T) {
	d := testDisplay()
	rng := rand.New(rand.NewPCG(42, 99))

	flagsChoices := []uint8{0, imageFlagCacheMe, imageFlagCacheReplaceMe, imageFlagCacheMe | imageFlagCacheReplaceMe}

	for step := 0; step < 400; step++ {
		id := uint64(rng.IntN(12) + 1)
		switch rng.IntN(6) {
		case 0:
			// Parse picture with varying sizes and cache flags.
			w := rng.IntN(8) + 1
			h := rng.IntN(8) + 1
			flags := flagsChoices[rng.IntN(len(flagsChoices))]
			msg := buildBitmapImageMsg(id, flags, w, h, byte(step))
			if _, err := d.parseImage(newMsgReader(msg), 4, false); err != nil {
				t.Fatalf("step %d parseImage pic: %v", step, err)
			}
		case 1:
			// Parse 1-bit mask with varying sizes and cache flags.
			w := (rng.IntN(4) + 1) * 8
			h := rng.IntN(8) + 1
			flags := flagsChoices[rng.IntN(len(flagsChoices))]
			msg := buildMaskImageMsg(id, flags, w, h, byte(step))
			if _, err := d.parseImage(newMsgReader(msg), 4, true); err != nil {
				t.Fatalf("step %d parseImage mask: %v", step, err)
			}
		case 2:
			// Direct storeCache with large slices near maxCacheBytes to stress budget checks.
			size := (rng.IntN(5) + 1) * (16 << 20)
			d.storeCache(id, &cacheEntry{
				img: &decodedImage{Width: 1, Height: size / 4, Pix: make([]byte, size)},
			})
		case 3:
			// Direct storeCache with nil entry.
			d.storeCache(id, nil)
		case 4:
			d.removeCache(id)
		case 5:
			if rng.IntN(10) == 0 {
				d.clearImageCache()
			} else {
				d.storeCache(id, &cacheEntry{maskBits: make([]byte, rng.IntN(128)+1), maskW: 8, maskH: 1})
			}
		}
		assertCacheInvariants(t, d, "property step")
	}
}
