// archive는 실행 권한을 지정해 tar.gz를 만든다 (Windows의 파일에는 실행 권한이 없다).
//
//	go run ./packaging/archive OUT.tar.gz DIR FILE=NAME[:x] ...
package main

import (
	"archive/tar"
	"compress/gzip"
	"log"
	"os"
	"strings"
	"time"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	if len(os.Args) < 4 {
		log.Fatal("usage: archive OUT.tar.gz DIR FILE=NAME[:x] ...")
	}
	f, err := os.Create(os.Args[1])
	must(err)
	z, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	t := tar.NewWriter(z)
	for _, arg := range os.Args[3:] {
		src, name, _ := strings.Cut(arg, "=")
		name, exec := strings.CutSuffix(name, ":x")
		data, err := os.ReadFile(src)
		must(err)
		mode := int64(0o644)
		if exec {
			mode = 0o755
		}
		must(t.WriteHeader(&tar.Header{Name: os.Args[2] + "/" + name, Mode: mode, Size: int64(len(data)), ModTime: time.Now(), Uname: "root", Gname: "root"}))
		_, err = t.Write(data)
		must(err)
	}
	must(t.Close())
	must(z.Close())
	must(f.Close())
}
