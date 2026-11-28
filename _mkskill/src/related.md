---
mkskill:
  pos: 250
  in: "*"
---

## Related projects

Two companion projects live in their own repositories:

- **[mskblob](https://github.com/pablo-botella/mskblob)** — the `.blob` asset container. miniskin packs items into external `.blob` sidecar files at build time (`blob-name` on a `<resource-list>`), and the application loads and serves them at runtime with this package, keeping heavy asset sets out of the Go binary. It is a standalone module, with its own CLI to inspect, list and dump a blob.
- **[mskmockws](https://github.com/pablo-botella/mskmockws)** — a small local web server for working on mockups. Before a build, the CSS, scripts and images a mockup needs are usually scattered around the project. mskmockws serves a root folder plus any number of virtual folders — directories on disk or `.blob` files — on localhost and with caching disabled, so a mockup can use the same root-relative URLs it will have once deployed.

### The `miniskin-web-server` block

A mockup may carry per-file settings for mskmockws inside a conditional on the variable `miniskin-web-server`:

```html
<!--%% if:miniskin-web-server %%>
{ "replace-text": [ ["{{.Title}}", "Sign In"] ] }
<%% end %%-->
```

miniskin gives the block no special treatment: it is an ordinary conditional on a variable that is never defined, so its content is dropped at build time, and the mixed tag forms keep the whole block inside one HTML comment when the file is opened raw. **Never define a variable named `miniskin-web-server`** — doing so would emit the block into the output. What goes inside the block is documented in mskmockws.
