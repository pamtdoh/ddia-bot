# DDIA Study Bot

## Build

- After editing any `templates/*.templ` file, run `templ generate` to regenerate the `*_templ.go` files before `go build`
- Full build: `templ generate && go build ./...`
- `templ generate` always reports `updates=0` regardless of actual changes. Ignore this count — it does not reflect whether files were regenerated. The command still works correctly; just check for errors in the output.
