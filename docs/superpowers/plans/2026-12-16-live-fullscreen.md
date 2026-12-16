# Live diagram fullscreen implementation plan

**Goal** Give the live gateway machines more breathing room and let users enlarge just the diagram on desktop and mobile.

**Architecture** Retain the same Vue stage, Three.js scene and stream when entering or leaving fullscreen. Move the only fullscreen control from the page filters into the diagram. Scale the models around their existing anchors and preserve the clickable regions. Keep playback, detail panels and the 2D view reachable.

**Tech stack** Vue 3, TypeScript, Three.js, Vitest, browser-use and Chromium.

## Acceptance and order

1. Add failing tests for the node and station geometry in flowSpace and flowBoard. Reduce the visual size of the client, model and provider icons and the six machines. Check alignment with the conveyor, trace links and overlays.
2. Extend LiveTopologyView fullscreen tests for a separate stage target, exit, browser cancellation and devices without native support. Add a labeled control next to the 3D and 2D switch in FlowStage. Keep the view reset icon distinct. Ensure the diagram fills the viewport while retaining the camera, request and dock state.
3. Show session governance, intent recognition, health probes, error classification and asynchronous Memora ingestion as linked services. Keep these separate from the six inline machines. Distinguish request signals from filtered counts and instance health. Never infer a Memora delivery from a session identifier.
4. Run Web tests, type checks, the production build and desktop and touch browser checks. Verify entry and exit, Escape, rotation, zoom, details, request replay and fallback. Check for overflow on short and narrow screens.
5. Reproduce the current 154 Web release, overlay only this change, verify the build and publish immutable assets before switching the HTML entry. Compare the origin and public hashes, verify WebGL and the live stream. Restore the previous entry if release checks show a regression.
