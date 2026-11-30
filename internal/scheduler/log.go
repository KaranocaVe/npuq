package scheduler

import (
	"bytes"
	"io"
	"os"
)

const maxLogBytes = 1 << 20

func tailLog(path string, lines int) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	offset := max(int64(0), info.Size()-maxLogBytes)
	data, err := io.ReadAll(io.NewSectionReader(file, offset, maxLogBytes))
	if err != nil {
		return "", false, err
	}
	search := bytes.TrimSuffix(data, []byte("\n"))
	for i := 0; i < lines; i++ {
		n := bytes.LastIndexByte(search, '\n')
		if n < 0 {
			return string(data), offset > 0, nil
		}
		if i == lines-1 {
			return string(data[n+1:]), false, nil
		}
		search = search[:n]
	}
	return "", false, nil
}
