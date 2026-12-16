package track

import "os"

// openFile 打开文件（单独抽出便于替换实现）
func openFile(path string) (*os.File, error) {
	return os.Open(path)
}
