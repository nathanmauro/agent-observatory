# Agent Observatory Android

Read-only Compose client for the Agent Observatory graph API.

Default server URL:

```text
http://10.0.2.2:3284
```

Use that from the Android emulator while the Go server is running on the Mac. For a physical device, either enter the Mac LAN address in the setup screen or run:

```sh
adb reverse tcp:3284 tcp:3284
```

The app only reads:

- `GET /api/v1/graph/root`
- `GET /api/v1/graph/nodes/{id}/children`
- `GET /api/v1/graph/search?q=...`
