# v1.2.0 — Reliable waypoint navigation, gamepad control & Cockpit HUD

This release makes autonomous waypoint navigation actually reliable on real surfaces,
adds full **game-controller** driving, and introduces a **Cockpit (HUD)** view.

## 🧭 Navigation that works on grass and concrete
- **Compass-primary heading**: the calibrated magnetometer plus a north offset learned
  from the GPS course is now the main heading source and works at any speed — even
  standing still. Course is derived from RTK **position deltas** instead of the RMC
  course field (which the receiver stops reporting at low speed). This was the root cause
  of the rover freezing or spinning in grass.
- **Agent-side compass calibration** (`compass.go`): hard-iron offset + soft-iron scale
  from a single turn, started/ended from the dashboard. After (re)calibration the north
  offset resets and the first drive re-aligns it from GPS (a short "aligning" segment),
  so a stale offset can no longer send the rover the wrong way.
- **Arc following + breakaway kick**: the rover keeps a forward component instead of
  pivoting in place, and briefly boosts a stalled command (0 RPM on high-grip surfaces)
  so it can start on concrete/pavement.
- **Lookahead decoupled from the arrival radius** (`NAV_LOOKAHEAD`): a tight RTK arrival
  radius no longer shortens the lookahead and makes the rover weave along the line.

## 🎮 Game-controller driving
- Drive from any Bluetooth/USB controller via the Gamepad API (tested with a Google
  Stadia pad in BT mode): left stick drive, STOP button, live axis/button readout.
- **D-pad up/down** step the speed limiter (±10 %), **A** toggles the headlights; both
  sync back from telemetry. The mapping is fully configurable in the `Pad` object —
  see the remap guide in [usage.md](usage.md#remapping-for-a-different-controller).

## 🚗 Cockpit (HUD)
- A full-screen head-up display: front camera fills the view, rear camera as a mirrored
  rear-view mirror, a circular speedometer with an inner **speed-level ring** (⚡ %),
  battery/signal + lights indicator, and a circular follow map. Fullscreen / Esc to close.
  It re-parents the existing camera and map views, so it adds no extra decoders and leaves
  the normal dashboard unchanged.

## 🔋 Other
- **Charging detection** inferred from the battery-percentage trend (no system charge signal exists).
- **Fixed:** the telemetry grid no longer jumps when a value wraps to two lines (e.g. RTK corrections).

## Notes
- **Dual-SIM:** both physical SIM slots work and route to the module's UIM1 line, so either
  slot is usable — but the EG25-G's second UIM line is not wired on this board, so there is
  no software dual-SIM / automatic failover. Use one slot.

## Upgrade
1. **Rover agent** — deploy the attached `roveragent` binary (navigation/compass/charging
   changes are agent-side). See [install-rover.md](install-rover.md); restart via
   *Service → Restart agent*.
2. **Server/dashboard** — update the `server/static/` files and hard-refresh the browser
   (**Ctrl+Shift+R**). No rebuild needed.

**Full changelog:** https://github.com/nmy77/rover-private/compare/v1.1.0...v1.2.0
