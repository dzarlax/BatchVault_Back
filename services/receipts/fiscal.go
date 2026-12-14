package receipts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	ErrPending     = errors.New("fiscal details pending")
	ErrInvalid     = errors.New("unsupported or invalid fiscal receipt")
	ErrUnavailable = errors.New("fiscal service unavailable")
)

type Invoice struct {
	Number     string
	PIB        string
	Merchant   string
	FiscalTime time.Time
	TotalMinor int64
	Groups     []Group
}

type Group struct {
	ID, Name, Code, GTIN, Unit, Quantity, UnitPrice string
	TotalMinor                                      int64
	Lines                                           []Line
}

type Line struct {
	Quantity   string
	TotalMinor int64
}

const (
	fiscalHost    = "suf.purs.gov.rs"
	maxFiscalBody = 1 << 20
)

// Only the public IPv4 service is supported. Dial the checked address directly,
// keeping the original DNS name on the request for certificate verification.
func publicFiscalIP(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}

func dialFiscal(ctx context.Context, _, address string) (net.Conn, error) {
	if address != fiscalHost+":443" {
		return nil, ErrInvalid
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", fiscalHost)
	if err != nil {
		return nil, ErrUnavailable
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range ips {
		if !publicFiscalIP(ip) {
			continue
		}
		conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
		if err == nil {
			return conn, nil
		}
	}
	return nil, ErrUnavailable
}

var fiscalClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext: dialFiscal, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10,
		MaxConnsPerHost: 8, IdleConnTimeout: 30 * time.Second,
	},
}

func fiscalURL(raw string) (string, error) {
	if len(raw) > 4096 || strings.ContainsAny(raw, "#&") {
		return "", ErrInvalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, fiscalHost) || u.User != nil || u.EscapedPath() != "/v/" || !strings.HasPrefix(u.RawQuery, "vl=") {
		return "", ErrInvalid
	}
	// Preserve literal '+' as base64 when pasted, then encode the single value.
	value, err := url.PathUnescape(strings.TrimPrefix(u.RawQuery, "vl="))
	if err != nil || strings.ContainsAny(value, "\r\n") {
		return "", ErrInvalid
	}
	data, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(data) == 0 {
		return "", ErrInvalid
	}
	return "https://" + fiscalHost + "/v/?vl=" + url.QueryEscape(value), nil
}

// Verify sends only the fiscal QR payload. Never expose URL-bearing HTTP errors.
func Verify(ctx context.Context, raw string) (Invoice, error) {
	return verifyFiscal(ctx, raw, fiscalClient)
}

func verifyFiscal(ctx context.Context, raw string, client *http.Client) (Invoice, error) {
	endpoint, err := fiscalURL(raw)
	if err != nil {
		return Invoice{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Invoice{}, ErrInvalid
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return Invoice{}, ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusAccepted:
		return Invoice{}, ErrPending
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return Invoice{}, ErrInvalid
	case http.StatusOK:
	default:
		return Invoice{}, ErrUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxFiscalBody+1))
	if err != nil || len(body) > maxFiscalBody {
		return Invoice{}, ErrUnavailable
	}
	return parseFiscal(body)
}

type fiscalResponse struct {
	Valid   json.RawMessage `json:"isValid"`
	Request *struct {
		TaxID           string `json:"taxId"`
		BusinessName    string `json:"businessName"`
		InvoiceType     *int   `json:"invoiceType"`
		TransactionType *int   `json:"transactionType"`
		Items           []struct {
			Name      string          `json:"name"`
			GTIN      string          `json:"gtin"`
			Quantity  json.RawMessage `json:"quantity"`
			UnitPrice json.RawMessage `json:"unitPrice"`
			Total     json.RawMessage `json:"totalPrice"`
		} `json:"items"`
	} `json:"invoiceRequest"`
	Result *struct {
		Number string          `json:"invoiceNumber"`
		Time   time.Time       `json:"sdcTime"`
		Total  json.RawMessage `json:"totalAmount"`
	} `json:"invoiceResult"`
	Journal string `json:"journal"`
}

func fiscalDecimal(raw json.RawMessage) *big.Rat {
	s := string(raw)
	if len(s) > 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if !amtInput.MatchString(s) {
		return nil
	}
	value, _ := new(big.Rat).SetString(strings.Replace(s, ",", ".", 1))
	return value
}

func fiscalMinor(raw json.RawMessage) (int64, bool) {
	v := fiscalDecimal(raw)
	if v == nil {
		return 0, false
	}
	v.Mul(v, big.NewRat(100, 1))
	return v.Num().Int64(), v.IsInt() && v.Num().IsInt64()
}

var storeCode = regexp.MustCompile("^[0-9]{1,32}$")

// Keep the complete label, including pack information, as the product key.
// Only extract an SKU from a recognized /unit/numeric-code suffix.
func fiscalUnit(name string) (unit, code string) {
	parts := strings.Split(name, "/")
	if len(parts) < 2 {
		return "unknown", ""
	}
	index := len(parts) - 1
	if index > 1 && storeCode.MatchString(strings.TrimSpace(parts[index])) {
		code = strings.TrimSpace(parts[index])
		index--
	}
	switch strings.ToLower(strings.TrimSpace(parts[index])) {
	case "kg", "\u043a\u0433":
		unit = "kg"
	case "g", "\u0433":
		unit = "g"
	case "l", "\u043b":
		unit = "l"
	case "ml", "\u043c\u043b":
		unit = "ml"
	case "kom", "kom.", "pcs", "\u043a\u043e\u043c":
		unit = "pcs"
	default:
		return "unknown", ""
	}
	return unit, code
}

func validFiscalText(s string) bool {
	return s != "" && len(s) <= 512 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func parseFiscal(body []byte) (Invoice, error) {
	var response fiscalResponse
	if json.Unmarshal(body, &response) != nil {
		return Invoice{}, ErrInvalid
	}
	switch string(response.Valid) {
	case "null":
		return Invoice{}, ErrPending
	case "true":
	default:
		return Invoice{}, ErrInvalid
	}
	request, result := response.Request, response.Result
	if request == nil || result == nil {
		return Invoice{}, ErrPending
	}
	if request.InvoiceType == nil || *request.InvoiceType != 0 || request.TransactionType == nil || *request.TransactionType != 0 {
		return Invoice{}, ErrInvalid
	}
	if len(request.Items) == 0 && strings.TrimSpace(response.Journal) == "" {
		return Invoice{}, ErrPending
	}
	// Journal-only layouts are unsupported until individually reconciled.
	if len(request.Items) == 0 || len(request.Items) > 1000 {
		return Invoice{}, ErrInvalid
	}
	inv := Invoice{Number: strings.TrimSpace(result.Number), PIB: strings.TrimSpace(request.TaxID), Merchant: strings.TrimSpace(request.BusinessName), FiscalTime: result.Time}
	total, ok := fiscalMinor(result.Total)
	if !ok || !validFiscalText(inv.Number) || !validFiscalText(inv.Merchant) || !storeCode.MatchString(inv.PIB) || inv.FiscalTime.IsZero() {
		return Invoice{}, ErrInvalid
	}
	inv.TotalMinor = total
	type key struct{ name, gtin, price string }
	indices := make(map[key]int)
	var quantities []*big.Rat
	for _, item := range request.Items {
		name, gtin := strings.TrimSpace(item.Name), strings.TrimSpace(item.GTIN)
		if !validFiscalText(name) || (gtin != "" && !storeCode.MatchString(gtin)) {
			return Invoice{}, ErrInvalid
		}
		unit, code := fiscalUnit(name)
		qty, price := fiscalDecimal(item.Quantity), fiscalDecimal(item.UnitPrice)
		paid, ok := fiscalMinor(item.Total)
		if !ok || paid > total || qty == nil || qty.Sign() <= 0 || (unit == "pcs" && !qty.IsInt()) || price == nil {
			return Invoice{}, ErrInvalid
		}
		// Both prices in the structured response already include discounts.
		if new(big.Rat).Mul(qty, price).FloatString(2) != big.NewRat(paid, 100).FloatString(2) {
			return Invoice{}, ErrInvalid
		}
		total -= paid
		k := key{name, gtin, amtString(price)}
		idx, found := indices[k]
		if !found {
			idx = len(inv.Groups)
			indices[k] = idx
			inv.Groups = append(inv.Groups, Group{ID: strconv.Itoa(idx + 1), Name: name, Code: code, GTIN: gtin, Unit: unit, UnitPrice: k.price})
			quantities = append(quantities, new(big.Rat))
		}
		group := &inv.Groups[idx]
		group.Quantity = amtString(quantities[idx].Add(quantities[idx], qty))
		if !amtInput.MatchString(group.Quantity) {
			return Invoice{}, ErrInvalid
		}
		group.TotalMinor += paid
		group.Lines = append(group.Lines, Line{Quantity: amtString(qty), TotalMinor: paid})
	}
	if total != 0 {
		return Invoice{}, ErrInvalid
	}
	return inv, nil
}
