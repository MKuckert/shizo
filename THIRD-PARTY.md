# Third-party code

- The agent skills declared in `apm.yml` are copied to `.claude/skills` and `.agents/skills`. Each has the license of its source in a `LICENSE` file next to it.
- The `pr` skill also contains text of the `show-me` skill from [humanlayer/skills](https://github.com/humanlayer/skills), under the license below.
- `docs/agents/` and `.claude/skills/ponytail` are adapted: the former from [mattpocock/skills](https://github.com/mattpocock/skills), the latter from [DietrichGebert/ponytail](https://github.com/DietrichGebert/ponytail). Their license is below.
- `.claude/skills/no-comments`, `.claude/agents/comment-sicko.md` and `.claude/skills/more-code-review` are adapted as well; see [`no-comments/CREDITS.md`](.claude/skills/no-comments/CREDITS.md) and [`more-code-review/CREDITS.md`](.claude/skills/more-code-review/CREDITS.md).

```text
MIT License

Copyright (c) 2026 Matt Pocock
Copyright (c) 2026 HumanLayer
Copyright (c) 2026 DietrichGebert

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
