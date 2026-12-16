# Gateway factory implementation plan

**Goal** Make each visible request traceable through the gateway, including a local rejection and the response to the client, while giving the diagram the full available width.

**Architecture** Keep /live, the existing SSE store and Three.js scene. Convert each request and its ordered observations into a trace. Use one set of anchors for the machines, conveyors, moving payloads and accessible hit targets. Keep the existing 2D fallback and expose the same observed details there.

**Tech stack** Vue 3, Three.js, TypeScript, vue-i18n, Vitest and browser-use.

## Acceptance and implementation order

1. In gatewayTrace and flowFlight, test a gateway limit, upstream limit, unknown source, security rejection, successful reply, partial sequence and retries. A gateway limit stops at the gate and returns without traversing a model or provider. An upstream limit keeps the dispatched path. Missing events stay missing. Show measured values including zero.
2. In FlowDock and LiveTopologyView, test collapsed summaries, live counts excluding idle entries, independent expansion, keyboard dismissal, narrow screens and selection. Overlay the existing list and detail actions on the diagram. A folded list keeps the selected route.
3. In flowSpace and flowBoard, test the six ordered stations, mobile bends, projected click targets and the entrance/exit of every rail. Build dedicated machines and conveyor belts for ingress, traffic control, inspection, routing, queueing and dispatch.
4. In threeFlow and FlowStage, animate the payload, operator mechanisms and return, with a persistent stop signal. Distinguish an observed action from a schematic connection. Match camera, replay and reduced motion behavior to the same request. Translate the station names and outcomes in the eight supported locales.
5. In LiveTopologyPreview, use development-only examples for success, gateway denial, provider failure and retry. Test fixture restoration. Use browser-use and desktop and touch Chromium to inspect the running preview, including narrow 2D mode, list actions, zoom, selection, replay, fallback, and station details. Capture example media without private traffic.

## Checks

Run focused Vitest before and after the relevant change. Run the Web suite, production build, responsive checks, locale checks and git diff --check. Review scope, evidence and the integrated result before merging. No change to backend behavior or production configuration.
