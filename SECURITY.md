# Security policy

This repository is public. Its security never depends on the code being secret: every check is enforced
on the server, all secrets come from environment variables, and production refuses to start with the
sample values in `backend/.env.example`.

## Reporting a vulnerability
Please **do not open a public issue**. Use GitHub's private reporting instead: *Security → Report a
vulnerability* on this repository. We acknowledge reports within 3 working days and aim to fix critical
issues within 7 days. Please give us a reasonable time to fix before disclosing.

In scope: the API, the web/mobile apps, the infrastructure configs in this repo. Out of scope: denial of
service and volumetric attacks, social engineering, findings that need a rooted/jailbroken device or a
compromised account of the reporter's own farm.

## Supported versions
Only the latest release (the newest `v*` tag) receives security fixes.

Engineering details: `docs/SECURITY.md`.
