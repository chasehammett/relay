# Learn relay from zero

This guide takes you from "what is a coding agent?" to being able to read, run, change and measure relay. No prior knowledge of relay is assumed. Some Go helps for the later pages, and page 7 teaches the Go relay uses.

Each page is one sitting of about 20 minutes. Pages 1, 2, 4, 6 and 7 read fine on a phone. Pages 3, 5 and 8 are better with a terminal open, because you will run things.

| # | page | you will be able to |
|---|---|---|
| 1 | [The idea](01-the-idea.md) | explain what relay is for, in two sentences |
| 2 | [Concepts](02-concepts.md) | use every relay term correctly |
| 3 | [One run, line by line](03-one-run.md) | read relay's output and say which code produced each line |
| 4 | [Code tour](04-code-tour.md) | find the code for any behaviour |
| 5 | [When things fail](05-when-things-fail.md) | predict what relay does when an agent breaks |
| 6 | [Measuring it](06-measuring.md) | read an eval report and know what it proves and what it doesn't |
| 7 | [The Go in relay](07-go-in-relay.md) | explain each Go technique relay uses, with its file |
| 8 | [Exercises](08-exercises.md) | change relay safely and prove the change works |

## Before you start

You need Go and git to run anything. To read, you need nothing.

```sh
git clone https://github.com/chasehammett/relay
cd relay
make demo        # one relay run with script agents, about 10 seconds
make eval-demo   # the measurement side, about 2 minutes
```

Neither demo needs an API key. Script agents stand in for the AI models, so you can see every moving part without paying for tokens or waiting on a model.

## How this guide relates to the other docs

- This guide teaches. Start here.
- [`README.md`](../../README.md) is the front page: what relay does and how to use it.
- [`docs/DESIGN.md`](../DESIGN.md) records every design decision and its trade-off.
- [`docs/EVALUATION.md`](../EVALUATION.md) is the full method behind `relay mine` and `relay eval`.
- [`docs/RESILIENCE.md`](../RESILIENCE.md) is the reference for failure handling.

The guide links into those documents rather than repeating them. Every file and function it names is checked in CI by `scripts/check_docs.py`, so if the code moves, the guide fails the build instead of quietly going stale.
