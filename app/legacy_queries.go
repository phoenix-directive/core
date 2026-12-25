package app

import (
	"github.com/gorilla/mux"
	"net/http"
)

// Register before the SDK's catch-all router. The old URLs otherwise match
// ContractInfo and Denom. Preserve query parameters and historical height
// headers by dispatching the request internally through the current gateway.
func registerLegacyQueries(router *mux.Router, gateway http.Handler) {
	alias := func(pattern, target string) {
		router.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			next := r.Clone(r.Context())
			next.URL.Path = target + mux.Vars(r)["denom"]
			next.URL.RawPath = ""
			next.RequestURI = next.URL.RequestURI()
			gateway.ServeHTTP(w, next)
		}).Methods(http.MethodGet)
	}
	alias("/cosmwasm/wasm/v1/contract/build_address", "/cosmwasm/wasm/v1/build_address")
	alias("/ibc/apps/transfer/v1/denoms/{denom:.+}/total_escrow", "/ibc/apps/transfer/v1/total_escrow/")
}
