# xLUNA rates for contracts

Both methods take the empty protobuf request on `phoenix.liquidstaking.v1.Query`.
The response has a decimal string `rate` in field 1 and an int64 `height` in
field 2. Stargate JSON quotes both fields. The protobuf string is also in
whole decimal units with 18 places, for example `1.012345678901234567`.

* `ExchangeRate` reads the caller's current transaction state, including
  earlier writes in the same transaction. Its height is the query context
  height. Two reads at that height may disagree.
* `CommittedExchangeRate` makes one store read. The application observes the
  rate after all end blockers succeed, including staking. Transactions in H
  normally see H−1. An external query of committed H normally sees H.
  Always check the returned height against the maximum age you can accept.
  A failed refresh retains the previous rate **and** height. Before the first
  successful refresh, including during the upgrade block or after genesis
  import, gRPC returns NotFound. Contracts should handle query failure without
  relying on error text. A restart from committed state retains the quote.
  A discarded block discards its quote too.

Both return the Pool reporting rate in LUNA per xLUNA. Sum the individually
rounded down delegation values and divide by receipt supply, truncating at 18
places. Zero supply returns `0.000000000000000000`. Deposits use exact backing
and settle rewards before pricing. Use DepositPreview to simulate a deposit.
Neither minting nor exits consults the cached quote. Ship the new allowlist
and end-block write together in the upgrade binary.

## Local SDK gas measurements

Reproduce with Go 1.27.5 on darwin/arm64, the repository overlays and
`go test -count=1 -v -run '^TestExchangeRate' ./x/liquidstaking/keeper`.
The fixture uses fresh gas meters and verifies actual position counts.
Equal-weight validators have 10,000 LUNA self-stake and populated identity,
website, security contact and details fields. Successive deposits increase
from 10 to 41 LUNA, one target per deposit, with a 2,500 bps pool cap.

| Positions | Pool | Live | Cached | End-block refresh | Pinned live gRPC | Pinned cached gRPC |
|---:|---:|---:|---:|---:|---:|---:|
|0|8471|1051|1075|4801|7126|7152|
|1|11853|4370|1075|8120|10445|7152|
|4|20208|12725|1075|16475|18800|7152|
|8|31354|23868|1075|27618|29943|7152|
|16|53652|46166|1075|49916|52241|7152|
|32|98260|90774|1075|94524|96849|7152|

The first three costs are keeper reads. Refresh includes initialization
check, live read and one write. The final columns include the full reflect
QuerySmart invocation. Unpinned code added 58,000 gas. Stargate added 52
gas live and 53 cached. Ten gRPC handler calls at 32 positions cost 907,740
live or 10,750 cached, excluding contract setup and guest execution.
Refresh took about 419 microseconds once at 32 positions. Hardware, cache
warmth, record sizes and height encoding vary. The regression budgets are
3,000 SDK gas per cached keeper read and 150,000 per refresh for these
fixtures. Network timing and heavier validator records require separate
measurement.
