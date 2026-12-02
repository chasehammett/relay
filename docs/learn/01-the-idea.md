# 1. The idea

## What a coding agent is

A coding agent is an AI model that can change code on its own. You give it a goal in plain English, such as "add rate limiting to the login handler". It reads files, edits them, runs commands, and reports back. Claude Code, Codex and OpenCode are coding agents you run from a terminal. A raw model, such as Amazon Ergo on Bedrock, becomes a coding agent once something gives it tools to read and write files. Relay does that for raw models.

## Why one agent on its own falls short

Hand one agent a large goal and three things go wrong:

1. **It loses the thread.** Long tasks have many steps, and models get worse the longer they go.
2. **It grades its own homework.** An agent that says "done, all tests pass" is sometimes wrong, and nothing checks it.
3. **It costs too much, or is not good enough.** The strongest models are expensive per token. The cheap ones are good at small, clear tasks but stumble on big or subtle ones.

## The relay approach

Relay borrows how a building crew works:

- An **architect** turns the goal into a plan of small tasks. This is the **planner**, a strong model.
- **Crew members** each build one task at a time, side by side. These are the **workers**, usually cheaper models.
- An **inspector** checks the finished building against the goal. This is the **verifier**, a strong model.
- **Building codes** apply to every piece of work, and nobody can argue with them. These are the **gates**: your project's own build and test commands.

The key rule: **gates decide, models advise.** A task only counts when your real tests pass. A model can say whatever it likes; the tests are the referee.

```
goal ─► planner ─► small tasks ─► workers (in parallel) ─► gates ─► verifier ─► done
                                       ▲                     │
                                       └──── retry with ─────┘
                                            the error
```

## Three things relay does

1. **Orchestrate.** Run the crew above over any mix of agents, with each task isolated so parallel work never collides. Your own code is never touched; results land on a separate git branch for you to review.
2. **Survive failures.** Agents crash, time out, and sometimes claim success without doing anything. Relay retries, falls back to another agent, and never turns a failure into a reported success.
3. **Measure.** "Does the crew beat one strong agent?" is a question with an answer. Relay builds tasks from real git history, hides the real tests from the agents, and grades the results. That way the claim "relay works" is backed by numbers, not by relay's own opinion.

## What relay is not

- It is not an AI model. It runs models; it doesn't contain one.
- It is not an IDE plugin or a chat app. It is a command-line tool.
- It does not merge anything into your branch. You review the result and merge it yourself.

## Check yourself

Answer in your own words before moving on:

1. Why does relay let your test commands, not a model, decide whether work is done?
2. Which role would you give the most expensive model, and why?
3. Where do relay's results end up, and what does that protect?

<details><summary>Answers</summary>

1. Models confidently approve broken code, and a cheap model retrying in a loop will eventually talk its way past a lenient judge. Tests can't be argued with.
2. The planner or the verifier. Planning and judging are where quality matters most and where the fewest tokens are spent. Workers do most of the typing, so cheap models there save the most money.
3. On a separate branch, `relay/<run-id>/integration`. Your checked-out branch and working files are never modified, so a bad run can't damage your work.

</details>

Next: [Concepts](02-concepts.md).
