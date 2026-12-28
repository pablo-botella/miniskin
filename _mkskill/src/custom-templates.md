---
mkskill:
  pos: 110
  in: readme
---

## Custom templates

The `template` attribute on `<bucket-list>` and `<bucket>` accepts three forms:

| Value | Source |
|---|---|
| _(empty)_ | Built-in `miniskin::default` |
| `miniskin::name` | Built-in named template |
| `path/to/file.tmpl` | Custom template file relative to contentPath |

```xml
<bucket-list template="my_embed.tmpl" ...>
    <bucket template="miniskin::mux" ... />
</bucket-list>
```

### Embed template

Available functions: `embedPath`, `embedVar`. Data: full `Result` struct.

### Bucket template

Available functions: `embedVar`, `mimeType`, `hasFlag`, `embedPkg`, `embedImport`, `dataRef`, `usesEmbed`, `inlineVars`. Data: `BucketList`, `Bucket`, `Items`.

To support [inline items](#inline-items) a bucket template has to:

- take an item's bytes from `{{dataRef .}}` — `content.FVar` for an embedded item, the module's own `FVar` for an inline one — rather than from `{{embedPkg}}.{{embedVar .}}`;
- import `{{embedImport}}` only `{{if usesEmbed}}`: a bucket with nothing embedded must not import the content package;
- end with `{{inlineVars}}`, which declares the inline items that have no `goname`.

Each item also carries `.Inline` and `.GoName`. The embed template never sees inline items.

If a custom embed template is used, custom bucket templates must also be provided (since variable names may differ).

