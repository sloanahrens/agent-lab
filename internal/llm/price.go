package llm

// Price is USD per million tokens. v1 stores one rate per model (the peak
// rate), which overestimates and so errs on the safe side.
type Price struct {
	InPerM  float64 `json:"in_per_m"`
	OutPerM float64 `json:"out_per_m"`
}

func (p Price) Cost(in, out int) float64 {
	return (float64(in)*p.InPerM + float64(out)*p.OutPerM) / 1e6
}
