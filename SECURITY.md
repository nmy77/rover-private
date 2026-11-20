# Security policy

## Reporting a vulnerability

Please **do not** open a public issue for security problems in this project. Use GitHub's
**Security → Report a vulnerability** (private vulnerability reporting) on this repository instead.
Include the affected component (agent, camstream, server, dashboard), version and steps to reproduce.

Issues in the **stock FrodoBots firmware or cloud** should be reported to FrodoBots, not here – and please do
not post vendor credentials or keys in issues or pull requests.

## Deployment hardening

* Use HTTPS only and long random values for `ROVER_TOKEN`, `DASH_PASSWORD` and `SECRET`.
* Do not expose plain-HTTP ports to the internet.
* The server's `data/` directory contains location history and camera images – protect and back it up
  accordingly.
* ADB on the rover's hotspot is unauthenticated (stock behaviour); protect the hotspot with a strong
  password.
