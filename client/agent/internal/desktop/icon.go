// icon.go 按现有 favicon.svg 的蓝底、白色 B 与圆点生成内嵌 DIB 图标。
// 同一资源用于托盘与发行程序图标，不加载工作目录里的外置图片。
package desktop

import "encoding/binary"

// IconDIB 返回 Windows 图标资源使用的 32 位 BGRA 位图和透明掩码；size 必须在 16..256。
func IconDIB(size int) []byte {
	if size < 16 || size > 256 {
		panic("unsupported icon size")
	}
	stride := ((size + 31) / 32) * 4
	data := make([]byte, 40+size*size*4+stride*size)
	binary.LittleEndian.PutUint32(data[0:], 40)
	binary.LittleEndian.PutUint32(data[4:], uint32(size))
	binary.LittleEndian.PutUint32(data[8:], uint32(size*2))
	binary.LittleEndian.PutUint16(data[12:], 1)
	binary.LittleEndian.PutUint16(data[14:], 32)
	binary.LittleEndian.PutUint32(data[20:], uint32(size*size*4))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := (float64(x)+.5)*48/float64(size), (float64(y)+.5)*48/float64(size)
			dx, dy := max(13-fx, fx-35, 0), max(13-fy, fy-35, 0)
			opaque := dx*dx+dy*dy <= 169
			color := [4]byte{232, 105, 52, 255}
			ring := (fx-24)*(fx-24) + (fy-26)*(fy-26)
			if fx >= 13 && fx <= 19 && fy >= 10 && fy <= 36 || ring <= 100 && ring >= 25 && fx >= 18 {
				color = [4]byte{255, 255, 255, 255}
			}
			if (fx-36)*(fx-36)+(fy-35)*(fy-35) <= 9 {
				color = [4]byte{255, 206, 183, 255}
			}
			row := size - 1 - y
			if !opaque {
				color = [4]byte{}
				data[40+size*size*4+row*stride+x/8] |= 1 << uint(7-x%8)
			}
			copy(data[40+(row*size+x)*4:], color[:])
		}
	}
	return data
}
