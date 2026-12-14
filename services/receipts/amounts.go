package receipts

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strings"

	"mobile-backend-go/utils"
)

// Part identifies a selected source line by its zero-based index within the group.
// Selected is in the receipt unit. Quantity is in the allocation's base unit.
type Part struct {
	Index      int
	Selected   string
	Quantity   string
	TotalMinor int64
}

// Allocation holds an ingredient's normalized quantity and its share of the paid amount.
type Allocation struct {
	Quantity   string
	Unit       string
	TotalMinor int64
	Lines      []Part
}

var (
	amtInput = regexp.MustCompile(`^[0-9]{1,12}([.,][0-9]{1,9})?$`)
	// Multiplying two inputs, scaling by 1000 and adding up to 1000 lines.
	amtNormalized = regexp.MustCompile(`^[0-9]{1,30}(\.[0-9]{1,18})?$`)
)

func amtPositive(s string, pattern *regexp.Regexp) (*big.Rat, error) {
	if !pattern.MatchString(s) {
		return nil, errors.New("invalid receipt quantity")
	}
	v, ok := new(big.Rat).SetString(strings.Replace(s, ",", ".", 1))
	if !ok || v.Sign() <= 0 {
		return nil, errors.New("receipt quantity must be positive")
	}
	return v, nil
}

// All quantities here come from decimal sums and products and terminate exactly.
func amtString(v *big.Rat) string {
	digits, _ := v.FloatPrec()
	return v.FloatString(digits)
}

func amtScale(source, packSize, packUnit string) (*big.Rat, string, error) {
	size, err := amtPositive(packSize, amtInput)
	if err != nil {
		return nil, "", err
	}
	switch source {
	case "kg", "g", "l", "ml":
		if source != packUnit || size.Cmp(big.NewRat(1, 1)) != 0 {
			return nil, "", errors.New("measured products must keep their receipt unit and scale")
		}
	case "pcs", "unknown":
		// The caller supplies confirmed contents per package or per unknown unit.
	default:
		return nil, "", errors.New("unsupported receipt unit")
	}
	var base string
	switch packUnit {
	case "kg", "g":
		base = "g"
	case "l", "ml":
		base = "ml"
	case "pcs":
		if !size.IsInt() {
			return nil, "", errors.New("a pack must contain whole pieces")
		}
		base = "pcs"
	default:
		return nil, "", errors.New("unsupported pack unit")
	}
	_, factor := utils.IngredientUnitScale(packUnit)
	return size.Mul(size, big.NewRat(factor, 1)), base, nil
}

// amtShare rounds once, half up, using the discounted line total. The unselected
// portion gets the remainder, so the shares can never exceed the paid amount.
func amtShare(total int64, taken, bought *big.Rat) int64 {
	share := new(big.Rat).Quo(taken, bought)
	share.Mul(share, big.NewRat(total, 1))
	share.Add(share, big.NewRat(1, 2))
	return new(big.Int).Quo(share.Num(), share.Denom()).Int64()
}

// Allocate consumes lines in receipt order, preserving line-specific rounding.
// Even excluded lines must reconcile to the verified group amount and quantity.
func Allocate(g Group, selected, packSize, packUnit string) (Allocation, error) {
	if len(g.Lines) == 0 || len(g.Lines) > 1000 || g.TotalMinor < 0 {
		return Allocation{}, errors.New("invalid receipt group")
	}
	quantity, err := amtPositive(g.Quantity, amtInput)
	if err != nil {
		return Allocation{}, err
	}
	take, err := amtPositive(selected, amtInput)
	if err != nil {
		return Allocation{}, err
	}
	if take.Cmp(quantity) > 0 || (g.Unit == "pcs" && !take.IsInt()) {
		return Allocation{}, errors.New("invalid selected quantity")
	}
	scale, unit, err := amtScale(g.Unit, packSize, packUnit)
	if err != nil {
		return Allocation{}, err
	}
	out := Allocation{Unit: unit, Quantity: amtString(new(big.Rat).Mul(take, scale))}
	unchecked := g.TotalMinor
	for i, line := range g.Lines {
		bought, err := amtPositive(line.Quantity, amtInput)
		if err != nil || (g.Unit == "pcs" && !bought.IsInt()) || line.TotalMinor < 0 || line.TotalMinor > unchecked {
			return Allocation{}, errors.New("invalid receipt line")
		}
		unchecked -= line.TotalMinor
		quantity.Sub(quantity, bought)
		if take.Sign() == 0 {
			continue
		}
		part := bought
		if take.Cmp(bought) < 0 {
			part = take
		}
		normalized := new(big.Rat).Mul(part, scale)
		if unit == "pcs" && !normalized.IsInt() {
			return Allocation{}, errors.New("selected quantity must yield whole pieces")
		}
		minor := amtShare(line.TotalMinor, part, bought)
		out.TotalMinor += minor
		out.Lines = append(out.Lines, Part{
			Index: i, Selected: amtString(part), Quantity: amtString(normalized), TotalMinor: minor,
		})
		take.Sub(take, part)
	}
	if unchecked != 0 || quantity.Sign() != 0 {
		return Allocation{}, errors.New("receipt lines do not match group totals")
	}
	return out, nil
}

// Combine adds compatible allocations for a single price row. The zero value
// of Allocation is a valid initial accumulator.
func Combine(a, b Allocation) (Allocation, error) {
	var out Allocation
	total := new(big.Rat)
	for _, item := range []Allocation{a, b} {
		if item.Quantity == "" && item.Unit == "" && item.TotalMinor == 0 && len(item.Lines) == 0 {
			continue
		}
		switch item.Unit {
		case "g", "ml", "pcs":
		default:
			return Allocation{}, errors.New("expected a normalized ingredient unit")
		}
		if out.Unit != "" && item.Unit != out.Unit {
			return Allocation{}, errors.New("cannot combine different ingredient dimensions")
		}
		q, err := amtPositive(item.Quantity, amtNormalized)
		if err != nil || (item.Unit == "pcs" && !q.IsInt()) {
			return Allocation{}, errors.New("invalid ingredient quantity")
		}
		if item.TotalMinor < 0 || item.TotalMinor > math.MaxInt64-out.TotalMinor || len(item.Lines) > 1000-len(out.Lines) {
			return Allocation{}, errors.New("ingredient totals exceed supported limits")
		}
		total.Add(total, q)
		out.Unit = item.Unit
		out.TotalMinor += item.TotalMinor
		out.Lines = append(out.Lines, item.Lines...)
	}
	if out.Unit != "" {
		out.Quantity = amtString(total)
		if !amtNormalized.MatchString(out.Quantity) {
			return Allocation{}, errors.New("ingredient quantity exceeds supported limits")
		}
	}
	return out, nil
}
