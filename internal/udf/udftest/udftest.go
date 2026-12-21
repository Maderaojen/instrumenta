// Package udftest builds small UDF images for tests.
package udftest

import (
	"encoding/binary"
	"sort"
	"strings"
)

const (
	sector    = 2048
	partStart = 300
)

type node struct {
	name     string
	children map[string]*node
	data     []byte
	dir      bool
	lbn      uint32
}

type builder struct {
	b    []byte
	next uint32 // next free block of the partition
}

func (w *builder) block(lbn uint32) []byte {
	n := int(partStart+lbn) + 1
	if len(w.b) < n*sector {
		w.b = append(w.b, make([]byte, n*sector-len(w.b))...)
	}
	return w.b[(n-1)*sector : n*sector]
}

func (w *builder) alloc(n int) uint32 {
	l := w.next
	w.next += uint32(n)
	return l
}

func put16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }
func put32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }

// Build returns an image holding files, keyed by "/"-separated path.
// The ISO 9660 volume label is set to label.
func Build(label string, files map[string][]byte) []byte {
	root := &node{dir: true, children: map[string]*node{}}
	for p, data := range files {
		cur := root
		parts := strings.Split(p, "/")
		for i, part := range parts {
			c := cur.children[part]
			if c == nil {
				c = &node{name: part, children: map[string]*node{}, dir: i < len(parts)-1}
				cur.children[part] = c
			}
			cur = c
		}
		cur.data = data
	}
	w := &builder{}
	// System area and descriptors.
	w.b = make([]byte, 300*sector)
	copy(w.b[16*sector+1:], "CD001")
	copy(w.b[16*sector+40:], label+strings.Repeat(" ", 32-len(label)))
	copy(w.b[17*sector+1:], "NSR02")
	avdp := w.b[256*sector:]
	put16(avdp, 0, 2)
	put32(avdp, 16, 3*sector)
	put32(avdp, 20, 32)
	pd := w.b[32*sector:]
	put16(pd, 0, 5)
	put32(pd, 188, partStart)
	lvd := w.b[33*sector:]
	put16(lvd, 0, 6)
	put32(lvd, 212, sector)
	put32(lvd, 248, sector)
	put32(lvd, 268, 1)
	lvd[440], lvd[441] = 1, 6
	put16(w.b[34*sector:], 0, 8)

	fsd := w.alloc(1)
	w.assign(root)
	put16(w.block(fsd), 0, 256)
	put32(w.block(fsd), 404, root.lbn)
	w.write(root, root)
	return w.b
}

func (w *builder) assign(n *node) {
	n.lbn = w.alloc(1)
	for _, c := range sorted(n) {
		w.assign(c)
	}
}

func sorted(n *node) []*node {
	var out []*node
	for _, c := range n.children {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func fid(name string, lbn uint32, char byte) []byte {
	b := make([]byte, 38)
	put16(b, 0, 257)
	nm := []byte{}
	if name != "" {
		nm = append([]byte{8}, name...)
	}
	b[18], b[19] = char, byte(len(nm))
	put32(b, 24, lbn)
	b = append(b, nm...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func (w *builder) write(n, parent *node) {
	data := n.data
	if n.dir {
		data = fid("", parent.lbn, 0x0A)
		for _, c := range sorted(n) {
			char := byte(0)
			if c.dir {
				char = 0x02
			}
			data = append(data, fid(c.name, c.lbn, char)...)
		}
	}
	// Lay out the data first: growing the image moves its bytes, so the
	// entry is filled in afterwards.
	var at uint32
	blocks := 0
	if len(data) > sector-176 {
		blocks = (len(data) + sector - 1) / sector
		at = w.alloc(blocks)
		for i := 0; i < blocks; i++ {
			copy(w.block(at+uint32(i)), data[i*sector:min(len(data), (i+1)*sector)])
		}
	}
	fe := w.block(n.lbn)
	put16(fe, 0, 261)
	fe[27] = 5
	if n.dir {
		fe[27] = 4
	}
	binary.LittleEndian.PutUint64(fe[56:], uint64(len(data)))
	if blocks == 0 {
		put16(fe, 34, 3) // embedded
		put32(fe, 172, uint32(len(data)))
		copy(fe[176:], data)
	} else {
		put16(fe, 34, 0) // short_ad
		put32(fe, 172, 8)
		put32(fe, 176, uint32(len(data)))
		put32(fe, 180, at)
	}
	for _, c := range sorted(n) {
		w.write(c, n)
	}
}
