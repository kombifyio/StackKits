package startercontent

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/brandpicture"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const letterMediaType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

// letter is a one-page Word document that any office program edits: the logo and
// the name of the household above, a line in its colour, and placeholders.
func letter(brand *resolvedplan.BrandProjection, words words, country string) ([]byte, error) {
	palette, err := brand.Palette()
	if err != nil {
		return nil, err
	}
	logo, err := brandpicture.Logo(brand, 512)
	if err != nil && !withoutPicture(err) {
		return nil, err
	}
	color := strings.ToUpper(strings.TrimPrefix(palette.AccentStrong, "#"))
	rtl := words.Album == allWords["ar"].Album
	line := func(text, paragraph, run string) string {
		if rtl {
			paragraph, run = "<w:bidi/>"+paragraph, run+"<w:rtl/>"
		}
		var body strings.Builder
		for index, part := range strings.Split(text, "\n") {
			if index > 0 {
				body.WriteString("<w:br/>")
			}
			body.WriteString(`<w:t xml:space="preserve">` + xmlText(part) + `</w:t>`)
		}
		return "<w:p><w:pPr>" + paragraph + "</w:pPr><w:r><w:rPr>" + run + "</w:rPr>" + body.String() + "</w:r></w:p>"
	}
	space := func(before, after int) string {
		return fmt.Sprintf(`<w:spacing w:before="%d" w:after="%d"/>`, before, after)
	}

	drawing := ""
	if len(logo) != 0 {
		// 18 mm, in English Metric Units.
		const edge = 648000
		drawing = fmt.Sprintf(`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%[1]d" cy="%[1]d"/><wp:docPr id="1" name="Logo" descr="%[2]s"/><a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:nvPicPr><pic:cNvPr id="1" name="logo.png"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:embed="logo"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%[1]d" cy="%[1]d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r><w:r><w:t xml:space="preserve">   </w:t></w:r>`, edge, xmlText(brand.DisplayName))
	}
	bidi, reading := "", ""
	if rtl {
		bidi, reading = "<w:bidi/>", "<w:rtl/>"
	}
	head := `<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="12" w:space="10" w:color="` + color + `"/></w:pBdr>` + bidi + `<w:spacing w:before="0" w:after="0"/><w:textAlignment w:val="center"/></w:pPr>` +
		drawing + `<w:r><w:rPr><w:b/><w:color w:val="` + color + `"/><w:sz w:val="40"/>` + reading + `</w:rPr><w:t xml:space="preserve">` + xmlText(brand.DisplayName) + `</w:t></w:r></w:p>`

	body := line(words.Sender, space(360, 240), `<w:color w:val="666666"/><w:sz w:val="16"/>`) +
		line(words.Recipient, space(0, 480), "") +
		line(words.Date, `<w:spacing w:before="0" w:after="480"/><w:jc w:val="right"/>`, "") +
		line(words.Subject, space(0, 280), `<w:b/><w:color w:val="`+color+`"/><w:sz w:val="26"/>`) +
		line(words.Greeting, space(0, 200), "") +
		line(words.Text, space(0, 480), "") +
		line(words.Closing, space(0, 720), "") +
		line(words.Name, space(0, 0), "")

	page := `<w:pgSz w:w="11906" w:h="16838"/>` // A4
	if slices.Contains([]string{"US", "CA", "MX", "CL", "CO", "PH", "VE"}, country) {
		page = `<w:pgSz w:w="12240" w:h="15840"/>` // Letter
	}
	const names = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"`
	const relations = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	parts := []struct {
		name    string
		content []byte
	}{
		{"[Content_Types].xml", []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/word/document.xml" ContentType="` + letterMediaType + `.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/></Types>`)},
		{"_rels/.rels", []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="document" Type="` + relations + `officeDocument" Target="word/document.xml"/></Relationships>`)},
		{"word/_rels/document.xml.rels", []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="styles" Type="` + relations + `styles" Target="styles.xml"/><Relationship Id="header" Type="` + relations + `header" Target="header1.xml"/></Relationships>`)},
		{"word/_rels/header1.xml.rels", []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="logo" Type="` + relations + `image" Target="media/logo.png"/></Relationships>`)},
		{"word/styles.xml", []byte(`<w:styles ` + names + `><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Arial" w:eastAsia="Microsoft YaHei"/><w:sz w:val="22"/><w:szCs w:val="22"/></w:rPr></w:rPrDefault><w:pPrDefault><w:pPr><w:spacing w:line="276" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style></w:styles>`)},
		{"word/header1.xml", []byte(`<w:hdr ` + names + `>` + head + `</w:hdr>`)},
		{"word/document.xml", []byte(`<w:document ` + names + `><w:body>` + body + `<w:sectPr><w:headerReference w:type="default" r:id="header"/>` + page + `<w:pgMar w:top="1418" w:right="1304" w:bottom="1134" w:left="1418" w:header="850" w:footer="567" w:gutter="0"/></w:sectPr></w:body></w:document>`)},
	}
	if len(logo) != 0 {
		parts = append(parts, struct {
			name    string
			content []byte
		}{"word/media/logo.png", logo})
	} else {
		parts = slices.DeleteFunc(parts, func(part struct {
			name    string
			content []byte
		}) bool {
			return part.name == "word/_rels/header1.xml.rels"
		})
	}

	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, part := range parts {
		// A fixed time keeps the file the same on every run.
		header := &zip.FileHeader{Name: part.name, Method: zip.Deflate, Modified: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		content := part.content
		if strings.HasSuffix(part.name, ".xml") || strings.HasSuffix(part.name, ".rels") {
			content = append([]byte(xml.Header), content...)
		}
		if _, err := writer.Write(content); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, errors.New("the document could not be packed")
	}
	return out.Bytes(), nil
}

func xmlText(text string) string {
	var out bytes.Buffer
	_ = xml.EscapeText(&out, []byte(text))
	return out.String()
}
