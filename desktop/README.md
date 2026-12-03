# Shiori desktop

A Tauri window onto a team's Shiori server. The bundled page in `src/` asks for the server address once, remembers it, and opens the server; **Server › Change Server…** returns to it. Server pages get no native access (`src-tauri/capabilities` covers only the bundled page).

```bash
bun install
bun run dev     # run from source
bun run build   # installers in src-tauri/target/release/bundle/
bun test        # address parsing
```

See `docs/guide/apps.md` for prerequisites and first-launch notes.
