package storage

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
	"unicode"
)

const (
	maxExtractedChars   = 8000
	maxDecompressedSize = 2 << 20 // 2 MiB per PDF stream
	pdfCharsPerLine     = 84
	pdfLinesPerPage     = 46
)

// GenerateSimplePDF renders a clean, valid, multi-page PDF 1.4 document using only the Go standard library.
// It uses standard Helvetica with WinAnsiEncoding so Spanish punctuation and accents render accurately.
func GenerateSimplePDF(title, body string) []byte {
	lines := make([]string, 0, 64)
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle != "" {
		lines = append(lines, wrapLine(cleanTitle, pdfCharsPerLine)...)
		lines = append(lines, strings.Repeat("-", minInt(len(cleanTitle), 60)))
		lines = append(lines, "")
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, wrapLine(rawLine, pdfCharsPerLine)...)
	}
	if len(lines) == 0 {
		lines = append(lines, "Documento generado por ExpedIA")
	}

	var pages [][]string
	for i := 0; i < len(lines); i += pdfLinesPerPage {
		end := i + pdfLinesPerPage
		if end > len(lines) {
			end = len(lines)
		}
		pages = append(pages, lines[i:end])
	}

	// Object numbering:
	// 1 = Catalog, 2 = Pages, 3 = Font (/F1 Helvetica WinAnsiEncoding)
	// For each page i: contentObj = 4 + 2*i, pageObj = 5 + 2*i.
	totalObjects := 3 + 2*len(pages)
	offsets := make([]int, totalObjects+1)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")

	writeObj := func(id int, content string) {
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, content)
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")

	kids := make([]string, 0, len(pages))
	for i := range pages {
		kids = append(kids, fmt.Sprintf("%d 0 R", 5+2*i))
	}
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(pages), strings.Join(kids, " ")))
	writeObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")

	for i, pageLines := range pages {
		contentID := 4 + 2*i
		pageID := 5 + 2*i

		var stream bytes.Buffer
		stream.WriteString("BT\n/F1 11 Tf\n14 TL\n50 760 Td\n")
		for idx, line := range pageLines {
			encoded := escapePDFWinAnsi(line)
			if idx == 0 {
				fmt.Fprintf(&stream, "(%s) Tj\n", encoded)
			} else {
				fmt.Fprintf(&stream, "T* (%s) Tj\n", encoded)
			}
		}
		stream.WriteString("ET\n")

		streamBytes := stream.Bytes()
		writeObj(contentID, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(streamBytes), string(streamBytes)))
		writeObj(pageID, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentID))
	}

	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", totalObjects+1)
	for id := 1; id <= totalObjects; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjects+1, xrefPos)
	return buf.Bytes()
}

// ExtractedDocument holds bounded, sanitized text extracted from a private case document.
type ExtractedDocument struct {
	Text        string
	Extractable bool
	Truncated   bool
	Notice      string
}

// ExtractDocumentText safely extracts readable text from supported private files without
// executing external tools or inventing content when OCR is unavailable.
func ExtractDocumentText(mediaType string, data []byte) ExtractedDocument {
	switch mediaType {
	case "application/pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return ExtractedDocument{
				Extractable: false,
				Notice:      "El archivo no tiene una cabecera PDF válida.",
			}
		}
		text, truncated := extractPDFText(data)
		if strings.TrimSpace(text) == "" {
			return ExtractedDocument{
				Extractable: false,
				Notice:      "El PDF no contiene texto extraíble directamente (posiblemente es un documento escaneado). Solicita confirmación o los datos clave al usuario si son necesarios.",
			}
		}
		return ExtractedDocument{
			Text:        text,
			Extractable: true,
			Truncated:   truncated,
		}
	case "image/jpeg":
		if len(data) < 3 || data[0] != 0xFF || data[1] != 0xD8 || data[2] != 0xFF {
			return ExtractedDocument{Extractable: false, Notice: "La imagen JPEG no tiene una cabecera válida."}
		}
		return ExtractedDocument{
			Extractable: false,
			Notice:      "El archivo es una imagen JPEG válida, pero la lectura óptica (OCR) no está habilitada en esta fase. Pide al usuario confirmar los datos si hace falta.",
		}
	case "image/png":
		if !bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47}) {
			return ExtractedDocument{Extractable: false, Notice: "La imagen PNG no tiene una cabecera válida."}
		}
		return ExtractedDocument{
			Extractable: false,
			Notice:      "El archivo es una imagen PNG válida, pero la lectura óptica (OCR) no está habilitada en esta fase. Pide al usuario confirmar los datos si hace falta.",
		}
	default:
		return ExtractedDocument{
			Extractable: false,
			Notice:      "Tipo de archivo no soportado para extracción de texto.",
		}
	}
}

func extractPDFText(data []byte) (string, bool) {
	var out strings.Builder
	truncated := false

	appendChunk := func(chunk string) {
		if truncated {
			return
		}
		cleaned := cleanExtractedText(chunk)
		if cleaned == "" {
			return
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		remaining := maxExtractedChars - out.Len()
		if len(cleaned) > remaining {
			out.WriteString(cleaned[:remaining])
			truncated = true
			return
		}
		out.WriteString(cleaned)
	}

	// Scan stream ... endstream blocks; attempt zlib inflate for FlateDecode streams,
	// and fall back to scanning uncompressed streams directly.
	pos := 0
	for pos < len(data) && !truncated {
		idx := bytes.Index(data[pos:], []byte("stream"))
		if idx < 0 {
			break
		}
		streamStart := pos + idx + len("stream")
		if streamStart < len(data) && data[streamStart] == '\r' {
			streamStart++
		}
		if streamStart < len(data) && data[streamStart] == '\n' {
			streamStart++
		}
		endIdx := bytes.Index(data[streamStart:], []byte("endstream"))
		if endIdx < 0 {
			break
		}
		streamBytes := data[streamStart : streamStart+endIdx]
		pos = streamStart + endIdx + len("endstream")

		candidate := streamBytes
		if zr, err := zlib.NewReader(bytes.NewReader(bytes.TrimSpace(streamBytes))); err == nil {
			if inflated, readErr := io.ReadAll(io.LimitReader(zr, maxDecompressedSize)); readErr == nil && len(inflated) > 0 {
				candidate = inflated
			}
			_ = zr.Close()
		}

		if bytes.Contains(candidate, []byte("Tj")) || bytes.Contains(candidate, []byte("TJ")) || bytes.Contains(candidate, []byte("BT")) {
			appendChunk(extractPDFOperatorsText(candidate))
		}
	}

	return strings.TrimSpace(out.String()), truncated
}

func extractPDFOperatorsText(stream []byte) string {
	var b strings.Builder
	i := 0
	for i < len(stream) {
		if stream[i] == '(' {
			i++
			depth := 1
			var token bytes.Buffer
			for i < len(stream) && depth > 0 {
				ch := stream[i]
				if ch == '\\' && i+1 < len(stream) {
					next := stream[i+1]
					switch next {
					case 'n':
						token.WriteByte('\n')
						i += 2
					case 'r':
						token.WriteByte('\r')
						i += 2
					case 't':
						token.WriteByte('\t')
						i += 2
					case '(', ')', '\\':
						token.WriteByte(next)
						i += 2
					default:
						// Octal escape \ddd
						if next >= '0' && next <= '7' {
							val := 0
							consumed := 0
							for k := 1; k <= 3 && i+k < len(stream); k++ {
								d := stream[i+k]
								if d < '0' || d > '7' {
									break
								}
								val = val*8 + int(d-'0')
								consumed++
							}
							token.WriteByte(byte(val & 0xFF))
							i += 1 + consumed
						} else {
							token.WriteByte(next)
							i += 2
						}
					}
					continue
				}
				if ch == '(' {
					depth++
					token.WriteByte(ch)
				} else if ch == ')' {
					depth--
					if depth > 0 {
						token.WriteByte(ch)
					}
				} else {
					token.WriteByte(ch)
				}
				i++
			}
			if token.Len() > 0 {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(winAnsiToUTF8(token.Bytes()))
			}
			continue
		}
		if stream[i] == 'T' && i+1 < len(stream) && (stream[i+1] == '*' || stream[i+1] == 'd' || stream[i+1] == 'D') {
			if b.Len() > 0 && b.String()[b.Len()-1] != '\n' {
				b.WriteByte('\n')
			}
			i += 2
			continue
		}
		i++
	}
	return b.String()
}

func cleanExtractedText(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r == '\n' || r == '\t' || r == ' ' || unicode.IsGraphic(r) {
			b.WriteRune(r)
		}
	}
	lines := strings.Split(b.String(), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, "\n")
}

func wrapLine(line string, width int) []string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}
	var out []string
	curr := words[0]
	for _, w := range words[1:] {
		if len([]rune(curr))+1+len([]rune(w)) <= width {
			curr += " " + w
		} else {
			out = append(out, curr)
			curr = w
		}
	}
	out = append(out, curr)
	return out
}

func escapePDFWinAnsi(s string) string {
	var b strings.Builder
	for _, r := range s {
		var ch byte
		switch {
		case r >= 32 && r <= 126:
			ch = byte(r)
		case r >= 160 && r <= 255:
			// Latin-1 / WinAnsi Spanish letters (á, é, í, ó, ú, ñ, ü, ¿, ¡, etc.)
			ch = byte(r)
		case r == '€':
			ch = 0x80
		case r == '—' || r == '–':
			ch = '-'
		case r == '«':
			ch = 0xAB
		case r == '»':
			ch = 0xBB
		default:
			ch = '?'
		}
		switch ch {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteByte(ch)
		default:
			if ch >= 128 {
				fmt.Fprintf(&b, "\\%03o", ch)
			} else {
				b.WriteByte(ch)
			}
		}
	}
	return b.String()
}

func winAnsiToUTF8(raw []byte) string {
	var b strings.Builder
	for _, c := range raw {
		switch {
		case c < 128:
			b.WriteByte(c)
		case c == 0x80:
			b.WriteRune('€')
		case c >= 0xA0:
			b.WriteRune(rune(c))
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
