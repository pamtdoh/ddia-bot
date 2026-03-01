# DDIA Study Bot

## Build

- After editing any `templates/*.templ` file, run `templ generate` to regenerate the `*_templ.go` files before `go build`
- Full build: `templ generate && go build ./...`
- `templ generate` uses content hashing, not timestamps. `updates=0` means the generated files already match the source — this is normal and does not indicate a problem. Only a non-zero update count or an error requires attention.
