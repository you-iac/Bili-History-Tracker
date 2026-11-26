// main_test.go 验证资源对象可由标准 PE 读取器解析，图标目录和 RVA 重定位完整。
package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"testing"
)

func TestCOFFContainsIconsAndManifest(t *testing.T) {
	resources := resourceData()
	object := coff(resources)
	f, err := pe.NewFile(bytes.NewReader(object))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || len(f.Sections) != 1 || f.Sections[0].Name != ".rsrc" {
		t.Fatal("invalid resource object")
	}
	section := f.Sections[0]
	if len(section.Relocs) != len(resources) {
		t.Fatal("missing resource relocations")
	}
	data, err := section.Data()
	if err != nil {
		t.Fatal(err)
	}
	for _, relocation := range section.Relocs {
		offset := binary.LittleEndian.Uint32(data[relocation.VirtualAddress:])
		size := binary.LittleEndian.Uint32(data[relocation.VirtualAddress+4:])
		if relocation.Type != 3 || int(offset+size) > len(data) {
			t.Fatal("invalid resource extent")
		}
	}
	if !bytes.Contains(data, []byte("asInvoker")) {
		t.Fatal("missing non-admin manifest")
	}
}

func TestImportDescriptorsIncludeLibrariesWithoutNamedSymbols(t *testing.T) {
	table := make([]byte, 60)
	binary.LittleEndian.PutUint32(table[12:], 100)
	binary.LittleEndian.PutUint32(table[32:], 200)
	read := func(address uint32) ([]byte, error) {
		if address == 100 {
			return []byte("kernel32.dll\x00"), nil
		}
		return []byte("ordinal-only.dll\x00"), nil
	}
	names, err := importNames(table, read)
	if err != nil || len(names) != 2 || names[1] != "ordinal-only.dll" {
		t.Fatal(names, err)
	}
	if _, err = importNames(table[:40], read); err == nil {
		t.Fatal("unterminated import table accepted")
	}
}
