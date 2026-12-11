# Changelog

## 0.2.0

Breaking change: the SDK no longer takes an API key. The Continua server has no
API keys; it picks the project from the request.

- `Continua`, `Continua.init()`, `EngineControlClient`, and `ActivityWorker` drop the
  `api_key` argument and no longer send `X-API-Key`. `Continua.init()` works with no
  argument: it sends to `http://localhost:8080`, and the server writes to its
  `default` project.
- New `project=` argument, sent as `X-Continua-Project`. The server creates the
  project on first use.
- New `token=` argument, sent as `Authorization: Bearer <token>`, for a server with
  `CONTINUA_AUTH_TOKEN` set.
- `endpoint`, `project`, and `token` default to `CONTINUA_ENDPOINT`, `CONTINUA_PROJECT`,
  and `CONTINUA_AUTH_TOKEN`. An argument wins over its environment variable.
- `Continua(...)` and `Continua.init(...)` take `endpoint` as their first positional
  argument. An endpoint that does not start with `http://` or `https://`, such as an
  old API key passed by position, raises `ValueError`.
- New `resolve_connection()` returns the URL and headers that the clients use, for
  your own REST requests to the same server and project.

To upgrade, remove `api_key=...` from every call. If you sent data to a project
other than `default`, pass `project=` or set `CONTINUA_PROJECT`.
