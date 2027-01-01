// Command plugin-alphavantage is the Grodt plugin alphavantage: the market-data provider "Alpha Vantage", which finds
// equities with Alpha Vantage's SYMBOL_SEARCH and prices them with its TIME_SERIES_DAILY, with a key used directly or
// through RapidAPI.
package main

import "github.com/grodt-app/grodt/sdk"

func main() {
	sdk.Serve(register)
}

// register registers the plugin's handlers on p with the real Alpha Vantage: the market-data provider "alphavantage".
func register(p *sdk.Plugin) {
	registerWith(p, newAlphaVantage())
}

// registerWith registers the plugin's handlers on p, the market-data provider "alphavantage", with a.
func registerWith(p *sdk.Plugin, a *alphaVantage) {
	in := func(c *sdk.Call) call { return call{c, c.Limit("alphavantage").Take, c.Settings().Get} }
	p.MarketData("alphavantage", sdk.MarketData{
		Search: func(c *sdk.Call, query string) ([]sdk.Candidate, error) { return a.search(in(c), query) },
		Code:   func(c *sdk.Call, i sdk.Instrument) (string, bool, error) { return a.code(in(c), i) },
		Prices: func(c *sdk.Call, code, from string) (sdk.PriceHistory, error) {
			return a.prices(in(c), code, from)
		},
	})
}
