// Command resources 生成 Windows amd64 COFF 图标/清单资源并核验桌面发行 PE。
// 只使用标准库，不下载资源编译器；生成文件由打包脚本临时管理。见 docs/client-windows-tray.md。
package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"bili-history-tracker/client/agent/internal/desktop"
)

type node struct {
	id           uint32
	children     []*node
	data         []byte
	offset, body uint32
}
type resource struct {
	kind, id uint32
	data     []byte
}

func resourceData() []resource {
	resources := []resource{}
	sizes := []int{16, 32, 48, 256}
	group := make([]byte, 6+14*len(sizes))
	binary.LittleEndian.PutUint16(group[2:], 1)
	binary.LittleEndian.PutUint16(group[4:], uint16(len(sizes)))
	for i, size := range sizes {
		dib := desktop.IconDIB(size)
		id := uint16(i + 1)
		resources = append(resources, resource{3, uint32(id), dib})
		entry := group[6+i*14:]
		entry[0], entry[1] = byte(size), byte(size)
		binary.LittleEndian.PutUint16(entry[4:], 1)
		binary.LittleEndian.PutUint16(entry[6:], 32)
		binary.LittleEndian.PutUint32(entry[8:], uint32(len(dib)))
		binary.LittleEndian.PutUint16(entry[12:], id)
	}
	resources = append(resources, resource{14, 1, group}, resource{24, 1, []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
<assemblyIdentity version="0.1.1.0" processorArchitecture="amd64" name="BiliHistoryTracker" type="win32"/>
<trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security></trustInfo>
<compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application></compatibility>
<application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings><dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness><longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware></windowsSettings></application>
</assembly>`)})
	return resources
}

// coff 构建 type/id/language 三级资源目录；每个 RVA 由链接器的 ADDR32NB 重定位修正。
func coff(resources []resource) []byte {
	root := &node{}
	child := func(parent *node, id uint32) *node {
		for _, n := range parent.children {
			if n.id == id {
				return n
			}
		}
		n := &node{id: id}
		parent.children = append(parent.children, n)
		return n
	}
	for _, r := range resources {
		language := child(child(child(root, r.kind), r.id), 0)
		language.data = r.data
	}
	var cursor uint32
	var leaves []*node
	var assign func(*node)
	assign = func(n *node) {
		n.offset = cursor
		if n.data != nil {
			cursor += 16
			leaves = append(leaves, n)
			return
		}
		sort.Slice(n.children, func(i, j int) bool { return n.children[i].id < n.children[j].id })
		cursor += uint32(16 + 8*len(n.children))
		for _, c := range n.children {
			assign(c)
		}
	}
	assign(root)
	for _, leaf := range leaves {
		cursor = (cursor + 3) &^ 3
		leaf.body = cursor
		cursor += uint32(len(leaf.data))
	}
	raw := make([]byte, cursor)
	put32 := func(offset, value uint32) { binary.LittleEndian.PutUint32(raw[offset:], value) }
	var fill func(*node)
	fill = func(n *node) {
		if n.data != nil {
			put32(n.offset, n.body)
			put32(n.offset+4, uint32(len(n.data)))
			copy(raw[n.body:], n.data)
			return
		}
		binary.LittleEndian.PutUint16(raw[n.offset+14:], uint16(len(n.children)))
		for i, c := range n.children {
			at := n.offset + 16 + uint32(i*8)
			put32(at, c.id)
			offset := c.offset
			if c.data == nil {
				offset |= 0x80000000
			}
			put32(at+4, offset)
			fill(c)
		}
	}
	fill(root)
	header := pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, NumberOfSections: 1, PointerToSymbolTable: 60 + uint32(len(raw)) + uint32(10*len(leaves)), NumberOfSymbols: 1}
	var output bytes.Buffer
	binary.Write(&output, binary.LittleEndian, header)
	section := struct {
		Name                                                       [8]byte
		VirtualSize, VirtualAddress, Size, Raw, Relocations, Lines uint32
		RelocationCount, LineCount                                 uint16
		Characteristics                                            uint32
	}{Size: uint32(len(raw)), Raw: 60, Relocations: 60 + uint32(len(raw)), RelocationCount: uint16(len(leaves)), Characteristics: 0x40000040}
	copy(section.Name[:], ".rsrc")
	binary.Write(&output, binary.LittleEndian, section)
	output.Write(raw)
	for _, leaf := range leaves {
		binary.Write(&output, binary.LittleEndian, leaf.offset)
		binary.Write(&output, binary.LittleEndian, uint32(0))
		binary.Write(&output, binary.LittleEndian, uint16(3))
	}
	symbol := make([]byte, 18)
	copy(symbol, ".rsrc")
	binary.LittleEndian.PutUint16(symbol[12:], 1)
	symbol[16] = 3
	output.Write(symbol)
	binary.Write(&output, binary.LittleEndian, uint32(4))
	return output.Bytes()
}

func verify(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	optional, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || optional.Subsystem != 2 {
		return errors.New("发行文件不是 Windows amd64 GUI 程序")
	}
	if f.Section(".rsrc") == nil || optional.DataDirectory[2].VirtualAddress == 0 {
		return errors.New("发行文件缺少内嵌图标/清单")
	}
	imports, err := importedLibraries(f, optional.DataDirectory[1])
	if err != nil {
		return err
	}
	allowed := map[string]bool{"kernel32.dll": true, "ntdll.dll": true, "user32.dll": true, "shell32.dll": true, "advapi32.dll": true, "ole32.dll": true, "gdi32.dll": true}
	for _, name := range imports {
		if !allowed[strings.ToLower(name)] {
			return fmt.Errorf("意外的外部 DLL 依赖：%s", name)
		}
	}
	return nil
}

// debug/pe.ImportedLibraries 尚未实现；直接读取导入描述符，包含只按序号导入的 DLL。
func importedLibraries(f *pe.File, directory pe.DataDirectory) ([]string, error) {
	readRVA := func(rva uint32) ([]byte, error) {
		for _, section := range f.Sections {
			if rva < section.VirtualAddress || rva-section.VirtualAddress >= section.Size {
				continue
			}
			data, err := section.Data()
			if err != nil {
				return nil, err
			}
			offset := uint64(rva - section.VirtualAddress)
			if offset >= uint64(len(data)) {
				break
			}
			return data[offset:], nil
		}
		return nil, errors.New("无效的 PE 导入地址")
	}
	if directory.VirtualAddress == 0 || directory.Size < 20 {
		return nil, errors.New("发行文件缺少有效导入目录")
	}
	data, err := readRVA(directory.VirtualAddress)
	if err != nil {
		return nil, err
	}
	if uint64(directory.Size) > uint64(len(data)) {
		return nil, errors.New("PE 导入目录越界")
	}
	return importNames(data[:directory.Size], readRVA)
}

func importNames(table []byte, readName func(uint32) ([]byte, error)) ([]string, error) {
	var libraries []string
	var zero [20]byte
	for offset := 0; offset+20 <= len(table); offset += 20 {
		descriptor := table[offset : offset+20]
		if bytes.Equal(descriptor, zero[:]) {
			return libraries, nil
		}
		name, err := readName(binary.LittleEndian.Uint32(descriptor[12:]))
		if err != nil {
			return nil, err
		}
		end := bytes.IndexByte(name[:min(len(name), 1024)], 0)
		if end <= 0 {
			return nil, errors.New("无效的 PE 导入 DLL 名称")
		}
		libraries = append(libraries, string(name[:end]))
	}
	return nil, errors.New("PE 导入目录缺少结束标记")
}

func main() {
	out := flag.String("out", "", "COFF 输出路径")
	check := flag.String("verify", "", "验证发行程序")
	flag.Parse()
	var err error
	if *check != "" {
		err = verify(*check)
	} else if *out != "" {
		err = os.WriteFile(*out, coff(resourceData()), 0600)
	} else {
		err = errors.New("需要 -out 或 -verify")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
