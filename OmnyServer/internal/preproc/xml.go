package preproc

import (
	"fmt"
	"strings"

	"github.com/antchfx/xmlquery"
)

// xmlXPathExtract извлекает текстовое содержимое узла XML по XPath-выражению.
func xmlXPathExtract(xpath, value string) (string, error) {
	doc, err := xmlquery.Parse(strings.NewReader(value))
	if err != nil {
		return "", fmt.Errorf("xml_xpath: invalid xml: %w", err)
	}
	nodes, err := xmlquery.QueryAll(doc, xpath)
	if err != nil {
		return "", fmt.Errorf("xml_xpath: %w", err)
	}
	if len(nodes) == 0 {
		return "", fmt.Errorf("xml_xpath: no match for %q", xpath)
	}
	return nodes[0].InnerText(), nil
}
