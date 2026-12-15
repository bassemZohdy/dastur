# Diagrams

The diagrams in the README, [ecosystem.md](../ecosystem.md) and [mirror.md](../mirror.md) are drawn by [archgram](https://www.npmjs.com/package/archgram) from the `.archgram.yaml` files here. Edit the spec, never the SVG. Each part and line names the sentence of the guide that states it, so `check` says when the text it came from has changed.

| Diagram | Spec | Shown in |
| --- | --- | --- |
| Two planes | [architecture.archgram.yaml](architecture.archgram.yaml) | [README](../../README.md) |
| How the ecosystem parts fit | [ecosystem.archgram.yaml](ecosystem.archgram.yaml) | [ecosystem.md](../ecosystem.md) |
| The bundle mirror | [mirror.archgram.yaml](mirror.archgram.yaml) | [mirror.md](../mirror.md) |

Check and redraw (Node 22 or later):

```
npx --yes archgram@0.10.1 check docs/diagrams/<name>.archgram.yaml
npx --yes archgram@0.10.1 build docs/diagrams/<name>.archgram.yaml
```
