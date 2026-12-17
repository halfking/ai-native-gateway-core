# Live service stations implementation plan

**Goal** Put the five services inside the rotating 3D topology, place routing decisions under client requests and keep the diagram controls accessible without page scrolling when statistics are collapsed.

**Architecture** Three.js service models and animated branches share the camera projection used for click targets. Request evidence controls activity, and session linkage remains distinct from an acknowledged Memora write. The two-dimensional fallback keeps the service inspector. A third dock uses the existing routing timeline. The diagram fits the available height after the header, filters and banners are measured.

**Tech stack** Vue, TypeScript, Three.js, Vitest, browser-use and Chromium.

1. Test the dock and move routing decisions into FlowDock. Keep the timeline reusable, preserve the client and provider drawers, support Escape and expose the same controls in fullscreen.
2. Test and build distinct models for session governance, intent recognition, probes, error analysis and Memora. Project models and connections with the conveyor, including the folded mobile layout. Keep selection and keyboard inspection available.
3. Test and implement branch direction, per-event lighting, replay, reduced motion and idle states. Derive failure origins from reported steps. Explain unknown origins without inventing a failed step.
4. Check the normal page at 1280×720, 1366×768, 1440×900 and 1920×1080. With statistics closed, verify that the services and camera controls fit within the viewport. Check expanded statistics, mobile touch, rotation, gateway focus, fullscreen and 2D fallback separately.
5. Run Web checks on both the integrated sources and the scoped 154 asset build. Verify the previous asset hashes before switching the entry, then verify the public files, live stream and real interactions. Retain the previous entry for rollback.
