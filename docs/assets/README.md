# Logo

`logo.svg` is the mark: an open book on a teal badge. The left page holds ordered rules, the last one amber because it is the required default. The right page holds a ring with an amber dot, the verdict. The Arabic word *dastur* means a book of rules, and Dastur evaluates them.

| File | Use |
| --- | --- |
| `logo.svg` | The mark alone, 80 by 80. |
| `logo-horizontal.svg`, `logo-horizontal-light.svg` | The mark with the word *dastur*, for light and for dark pages. |
| `wordmark.svg`, `wordmark-light.svg` | The word *dastur* alone. |
| `wordmark-ar.svg`, `wordmark-ar-light.svg` | The Arabic word دستور alone. |
| `../../studio-ui/src/favicon.svg` | The mark simplified for 16 to 32 px: two bars instead of three. Studio uses it as its favicon and next to its name. |

- Colours: teal `#0F6E56`, amber `#EF9F27`, ink `#0B2B24` on light pages, white on dark ones. The badge is opaque, so the mark itself works on both. The README picks the lockup with `prefers-color-scheme`.
- The words are outlines, so no font is needed to show them. Latin is Inter Medium, Arabic is Noto Sans Arabic Medium, both under the SIL Open Font License. `make-wordmark.py` redraws them and says how to run it.
- Keep a clear margin of a quarter of the badge width around the mark, and do not use it below 16 px.
