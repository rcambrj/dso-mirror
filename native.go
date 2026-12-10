package main

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
)

func loadNativeHelper(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxHelper = 16 * 1024
	binary, err := io.ReadAll(io.LimitReader(f, maxHelper+1))
	if err != nil {
		return nil, err
	}
	if len(binary) > maxHelper {
		return nil, fmt.Errorf("native helper exceeds %d bytes", maxHelper)
	}
	header, err := elf.NewFile(bytes.NewReader(binary))
	if err != nil || header.Class != elf.ELFCLASS32 || header.Data != elf.ELFDATA2LSB || header.Machine != elf.EM_ARM || header.Type != elf.ET_EXEC {
		return nil, fmt.Errorf("native helper must be a static little-endian ARM executable")
	}
	for _, prog := range header.Progs {
		if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
			return nil, fmt.Errorf("native helper must not require a dynamic loader")
		}
	}
	return binary, nil
}

type helperDecoder string

const (
	helperOctal  helperDecoder = "OCTAL"
	helperBase64 helperDecoder = "B64"
	helperUU     helperDecoder = "UU"
)

func gzipUpload(data []byte) ([]byte, error) {
	var zip bytes.Buffer
	z := gzip.NewWriter(&zip)
	if _, err := z.Write(data); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return zip.Bytes(), nil
}

func shellDecode(data []byte, decoder helperDecoder) (string, error) {
	var command strings.Builder
	switch decoder {
	case helperBase64:
		fmt.Fprintf(&command, "printf '%%s\\n' '%s' | base64 -d", base64.StdEncoding.EncodeToString(data))
	case helperUU:
		command.WriteString("printf '%s\\n' 'begin-base64 600 payload'")
		encoded := base64.StdEncoding.EncodeToString(data)
		for len(encoded) != 0 {
			n := min(60, len(encoded))
			fmt.Fprintf(&command, " '%s'", encoded[:n])
			encoded = encoded[n:]
		}
		command.WriteString(" '====' | uudecode -o -")
	case helperOctal:
		return shellDecodeOctal(data), nil
	default:
		return "", fmt.Errorf("unknown helper decoder %q", decoder)
	}
	return command.String(), nil
}

func shellDecodeOctal(data []byte) string {
	var command strings.Builder
	command.WriteString("printf '%b' '")
	for _, b := range data {
		fmt.Fprintf(&command, `\0%03o`, b)
	}
	command.WriteByte('\'')
	return command.String()
}

func embedNativeHelper(binary []byte, script string, decoder helperDecoder) (string, error) {
	if decoder == helperOctal {
		zip, err := gzipUpload(binary)
		if err != nil {
			return "", err
		}
		return "install_native() {\n  " + shellDecodeOctal(zip) +
			` > "$tmp/helper.gz" && gzip -dc "$tmp/helper.gz" > "$tmp/helper" && chmod 700 "$tmp/helper";` + "\n};\n" + script, nil
	}
	decode, err := shellDecode(binary, decoder)
	if err != nil {
		return "", err
	}
	script = "install_native() {\n  " + decode +
		` > "$tmp/helper" && chmod 700 "$tmp/helper";` + "\n};\n" + script
	zip, err := gzipUpload([]byte(script))
	if err != nil {
		return "", err
	}
	return packedStreamer(zip, decoder)
}

func packedStreamer(zip []byte, decoder helperDecoder) (string, error) {
	decode, err := shellDecode(zip, decoder)
	if err != nil {
		return "", err
	}
	// gzip can emit text before detecting a corrupt archive. Run the script
	// only after gzip has successfully checked the complete stream.
	return "script=$(" + decode + ` | gzip -dc) || { printf '\n%s ERROR cannot unpack streamer\n' "$1"; exit 1; };` +
		"\n" + `exec sh -c "$script" "$0" "$@"`, nil
}
