# OWASP Top 10:2025 checklist for diffs

Source: [OWASP Top 10:2025](https://owasp.org/Top10/2025/). Each category reads *what it is* → *what to look for in a diff* → *typical fix*. Signals are leads, not verdicts: confirm each one by tracing whether untrusted input actually reaches it and whether the stack already neutralises it.

## A01 Broken Access Control (incl. SSRF)

Users act outside their intended permissions.

- New or changed endpoints, handlers, or resolvers without an authorisation check, or with a check weaker than their siblings.
- Object lookups by client-supplied ID without an ownership/tenant filter (IDOR): `findById(req.params.id)`.
- Role or permission decided from client-controlled data (hidden fields, JWT claims not verified, headers like `X-User-Id`).
- Path traversal: user input joined into file paths without normalisation and a root check.
- CORS widened (`*`, reflected origin with credentials); CSRF protection disabled on state-changing routes.
- SSRF: server fetches a URL or host derived from user input without an allowlist; internal metadata endpoints reachable.

→ Deny by default; enforce authorisation server-side on every access; scope queries to the caller; allowlist outbound targets.

## A02 Security Misconfiguration

Insecure defaults, overly open settings, or leftover debug features.

- Debug mode, verbose error pages, stack traces, or admin consoles enabled in production config.
- Security headers removed or weakened (CSP, HSTS, `X-Frame-Options`); cookies without `Secure`, `HttpOnly`, `SameSite`.
- Overly broad IAM/RBAC policies, public buckets, open ports, permissive network rules in IaC.
- XML parsers with external entities enabled (XXE); default credentials; sample/test endpoints shipped.
- Secrets hard-coded in code, config, or committed `.env` files.

→ Secure-by-default config per environment; least privilege; secrets from a secret store.

## A03 Software Supply Chain Failures

Compromise through dependencies, build systems, or distribution.

- New dependencies: unmaintained, typo-squat-like names, unnecessary for the feature, or pulled from unofficial registries/URLs.
- Version ranges loosened, lockfile removed or out of sync with the manifest.
- CI/CD changes: unpinned third-party actions/images (`@main`, `:latest`), secrets exposed to untrusted PR workflows (`pull_request_target`), new `curl | sh` steps.
- Install scripts (`postinstall`) or build plugins with network or file system side effects.

→ Pin versions and digests; keep lockfiles; review new dependencies; least-privilege CI tokens.

## A04 Cryptographic Failures

Sensitive data unprotected or protected with weak cryptography.

- Weak or misused primitives: MD5/SHA-1 for security, ECB mode, static or reused IVs/nonces, home-grown crypto.
- Passwords hashed without a slow KDF (bcrypt, scrypt, Argon2, PBKDF2).
- `Math.random()`-style PRNGs for tokens, IDs, or secrets.
- TLS verification disabled (`verify=False`, `rejectUnauthorized: false`), plain HTTP for sensitive data.
- Sensitive data (PII, tokens, keys) stored or logged in clear text; keys in source.

→ Vetted libraries with modern algorithms; CSPRNG; TLS verified; encrypt sensitive data at rest.

## A05 Injection (incl. XSS)

Untrusted input interpreted as code or commands.

- SQL/NoSQL/LDAP/XPath built by string concatenation or interpolation instead of parameters.
- OS commands with user input (`exec`, `system`, `shell=True`, backticks).
- Template or expression evaluation of user input (`eval`, SSTI, unsafe deserialisers turned interpreters).
- XSS: output escaping bypassed (`innerHTML`, `dangerouslySetInnerHTML`, `|safe`, `v-html`, `html_safe`), user data in `href`/`src` without scheme checks.
- Header/log injection: unsanitised CR/LF in headers or log lines.
- LLM prompt injection: untrusted content concatenated into prompts whose output drives tools, queries, or privileged actions.

→ Parameterised APIs; context-aware output encoding; allowlist validation; never pass user input to an interpreter.

## A06 Insecure Design

Missing or flawed security controls at the design level; no implementation fixes it.

- Business flows without abuse limits: no rate limiting on login, OTP, signup, coupon, or expensive operations.
- Trust placed in client-side checks only; workflow steps that can be skipped or replayed.
- Missing tenant isolation in a multi-tenant feature; race conditions on balances, quotas, or one-time actions (TOCTOU).
- Features that expose more data than the use case needs.

→ Threat-model the flow; enforce invariants server-side; limits and idempotency on sensitive operations.

## A07 Authentication Failures

Weaknesses in confirming identity and managing sessions.

- Credential checks that allow brute force or user enumeration (different errors or timings for unknown users).
- Session IDs or tokens not rotated on login/privilege change, not invalidated on logout, or exposed in URLs.
- JWTs accepted with `alg: none`, unverified signatures, missing expiry/audience checks.
- Password reset or MFA flows with guessable, long-lived, or reusable tokens.
- Non-constant-time comparison of secrets.

→ Use the framework's auth; rotate and expire sessions; verify tokens fully; constant-time comparisons.

## A08 Software or Data Integrity Failures

Code or data trusted without verifying its integrity.

- Unsafe deserialisation of untrusted data (`pickle`, Java native serialisation, `yaml.load`, `BinaryFormatter`).
- Updates, plugins, or artifacts downloaded and executed without signature or checksum verification.
- Webhooks or callbacks processed without signature verification.
- Client-held state (cookies, hidden fields) trusted without a MAC.

→ Safe data formats and loaders; verify signatures; sign client-held state.

## A09 Security Logging & Alerting Failures

Attacks go unnoticed because events aren't logged or alerts don't fire.

- New security-relevant actions (login, permission change, payment, admin action) without an audit log entry.
- Security failures (auth denied, validation rejected) swallowed silently.
- Logs containing secrets, tokens, passwords, or unnecessary PII.
- Removed or weakened alerting/monitoring hooks.

→ Log security events with context, never secrets; make sure alerts exist for them.

## A10 Mishandling of Exceptional Conditions

Errors, edge cases, and failures handled in a way that opens a hole.

- Fail-open: exceptions in auth, validation, or payment paths that let the request through (`catch { return true }`).
- Empty or over-broad catch blocks hiding failures; partial transactions left committed after an error.
- Error messages leaking internals (stack traces, SQL, paths) to clients.
- Missing limits on input size, recursion, or resource use (DoS via large payloads, ReDoS, zip bombs).
- Unchecked return values or null/undefined paths on security decisions.

→ Fail closed; roll back on error; generic client errors with detailed server logs; bound resources.
