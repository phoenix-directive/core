# Proto files kept for the API docs

`cosmos/params/v1beta1` is copied unchanged from Cosmos SDK v0.53.0
(Apache-2.0). SDK v0.55 still serves the params queries but no longer ships
their proto files, and `scripts/protoc-swagger-gen.sh` needs them to describe
those routes. Nothing here is compiled into the binary.
