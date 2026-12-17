---
title: "The harness sets how much the model has to think"
description: "On the same task, with the same model, Ogcode used 8,922 reasoning tokens to opencode's 40,628, and both solved it every time. The model did not get smaller. The environment made the route shorter."
pubDate: 2026-12-17
tags: ["agents", "reasoning", "benchmark", "harness", "efficiency"]
hero: "/blog/media/covers/harness-sets-the-thinking.svg"
heroAlt: "Two eyelets joined by two cords. A short orange cord runs almost straight between them; a grey-green cord below it wanders through a long series of waves before reaching the same end."
ogImage: "https://ogcode.in/blog/media/harness-sets-the-thinking-hero.jpg"
---

Give two equally capable people the same task and the same facts. Put one in an airport where every sign points the way. Put the other in a maze. They can be just as smart as each other, and the person in the maze will still have to think far harder to arrive at the same place. Some of them will not arrive at all.

Something similar happens when a language model works inside a coding agent.

**In short:** a reasoning model writes down its thinking before it acts, and those thinking tokens cost money and time. On our latest benchmark, the same model on the same task needed a median of **8,922 reasoning tokens in Ogcode and 40,628 in opencode**. That is **31,706 fewer tokens, 78% less**, for the same result: both agents solved every run. A model has a natural tendency to think. A good harness gives it less to think about.

## What a reasoning token is

Modern models do not answer immediately. Before they write a line of code or call a tool, they work through the problem in a private scratchpad: what they know, what they still need, which option looks best, what could go wrong. The text of that scratchpad is not shown to you. The tokens are counted, billed as output, and they take time to produce.

People call them reasoning tokens, or thinking tokens. Both names describe the same thing: the work a model does to decide what to do next.

That scratchpad is not free, and it is not infinite. Every token spent working out where a file might be, or what a tool result meant, or which of four approaches was already tried, is a token not spent on the actual problem. A model that has to think its way through the building has less attention left for the work inside it.

So when one agent uses less than a quarter of the reasoning tokens another agent uses, there are two ways to read it. The unflattering reading is that the model was careless and got lucky. The other reading is that the task did not require as much deliberation, because the environment made the next move easier to see. The rest of this post is about why we think the second reading is the right one.

## The measurement

Here is the headline number, on its own.

<figure class="bp-chart">
  <div class="bp-chart-pan" tabindex="0">
    <img src="/blog/media/reasoning-tokens.svg" alt="Horizontal bars on a linear scale: median reasoning tokens per task, 8,922 for ogcode and 40,628 for opencode, a gap of 31,706 tokens or 78 percent less. Dots show every run: ogcode 6,976, 8,922 and 9,543; opencode 32,728, 42,726 and 40,628." width="960" height="450" loading="lazy">
  </div>
  <figcaption>Median reasoning tokens per task: 8,922 for Ogcode and 40,628 for opencode. The gap is 31,706 tokens, or 78% less thinking for the same solved task. Each dot is one run, and every Ogcode run used fewer reasoning tokens than every opencode run.</figcaption>
</figure>

The task is `ollama-quant-policy`, one of the bundled benchmark tasks: a trimmed Ollama source tree with a failing test in the `create` package and an eight-file regression behind it. Both agents got the same task description and the same model, Muse Ember 1.1, at explicit medium effort. Ogcode v0.67.0 ran against opencode 1.19.6, three times each, on 17 December 2026.

Every token was counted on the wire. A small loopback proxy sat between each agent and the model provider and read the usage numbers from the provider's own responses. It also recorded the effort level each chat request carried, and every request from both agents said medium. Neither agent marked its own homework.

The per-run numbers are:

- **Ogcode:** 6,976, 8,922 and 9,543 reasoning tokens. Median 8,922.
- **opencode:** 32,728, 42,726 and 40,628 reasoning tokens. Median 40,628.

The two ranges do not even overlap. The most Ogcode spent on any run, 9,543, is still less than the least opencode spent on any run, 32,728.

The rest of the run tells the same story:

| Median per task | Ogcode | opencode |
| --- | ---: | ---: |
| Reasoning tokens | 8,922 | 40,628 |
| Output tokens | 15,846 | 49,884 |
| Turns | 18 | 41 |
| Tool calls | 53 | 61 |
| Task time | 100.1 s | 291.4 s |
| Cost | $0.0161 | $0.0402 |
| Solved | 3 of 3 | 3 of 3 |

Fewer turns, fewer tool calls, shorter runs, lower cost. All of it lands in the same direction as the reasoning number, which is what you would expect if the difference is how much navigating the model had to do.

The full method, the raw per-run measurements and the cross-checks are in the repository: [the ollama-quant-policy benchmark report](https://github.com/prasenjeet-symon/ogcode/blob/main/benchmark/examples/ollama-quant-policy/report.md). You can also [run the benchmark yourself](https://github.com/prasenjeet-symon/ogcode/blob/main/benchmark/README.md).

## The airport and the maze

<figure class="bp-chart">
  <div class="bp-chart-pan" tabindex="0">
    <img src="/blog/media/reasoning-airport-maze.svg" alt="Two panels. Left, ogcode, drawn as an airport: one short orange cord runs from start to answer, with every sign pointing the same way. Right, opencode, drawn as a maze: the same start and the same answer, joined by a long grey-green cord that winds through the corridors and doubles back at two dead ends. A key underneath says a short route means less thinking and a long route means much more thinking." width="960" height="480" loading="lazy">
  </div>
  <figcaption>A sketch, not a measurement: the same model, the same task, two environments. One is laid out so the route is short; the other makes the model walk further and turn back. The cord is the route, and its length is the thinking.</figcaption>
</figure>

Think about what happens in an airport. Before you have even found your gate, the building has already told you where it is. The signs repeat the same direction at every junction. The corridors are wide and their names are consistent. You do not stand in the middle of a terminal reasoning about what the architect might have meant. You read the sign, you walk, you arrive. The building did the remembering so that you did not have to.

A maze is built the opposite way, and it is not built badly by accident. Every junction asks a question. The walls block the view, so two corridors look the same until you have walked down one. You have to keep a map in your head, remember which ways you already tried, and reason your way back out of each dead end. An intelligent person in a maze will think much longer than the same person in an airport, and may still fail to find the exit.

The point is not that mazes are unfair to people. The point is that the environment, not the person's intelligence, decides how much thinking the trip requires.

A model is not a person, but the shape of the problem is the same. At every step a model looks at what is in front of it and decides what to do next. If the next move is obvious, a sentence or two of reasoning settles it. If the next move could be five different things and nothing in front of it says which, the model has to reason through all five before it touches a tool. Do that forty times and the bill is not in the work. It is in the thinking.

> In a maze, thinking goes into the environment. It does not go into the task.

## What makes an environment a maze for a model

A maze for an agent is rarely a set of physical walls. It is usually made of small uncertainties: where the thing is, what the tool returned, what we decided earlier, whether this is finished yet. Each one is small. Together they are what the reasoning scratchpad is full of.

Ogcode is built to remove as many of those uncertainties as it can. The architecture and the tools are arranged so that the next useful move is visible, and the model can spend its thinking on the work instead of the navigation.

**Finding the place.** A maze makes you open doors to learn where you are. Ogcode starts the agent with a codebase map: the project is indexed by folder and file with short topic labels, and the agent descends by label instead of guessing at paths with a search. Reading the map is one look. Guessing your way around a codebase is twenty. The difference is not only tokens. A map turns a string of maybes into a direction.

**Reading what a tool returned.** A tool that dumps a huge file or a whole spreadsheet into the conversation opens a corridor in every direction at once. Ogcode caps what a single tool result can put in front of the model, and it builds ways for the model to ask specific questions of large documents: PDFs and Word files get page labels, and spreadsheets can be queried with SQL instead of loaded row by row. The best token is the one that never enters the request. That is also the token the model never has to reason about.

**Remembering the earlier turns.** An agent that has to re-read its own past to recover a decision is walking a maze it built itself. Ogcode writes decisions and findings down in a session file and a project file, and each turn starts from a compact request rather than a growing transcript. The model knows what it already worked out, so it does not have to work it out again. We wrote about the mechanics in [the post about the context window](/blog/context-budget-64k/) and [why a long session beats a fresh one](/blog/long-session-beats-fresh/).

**Knowing what is left.** A maze has no exit sign. A good agent gets clear, checkable goals and tools to verify its own work: run the test, read the failure, run it again. A loop that can tell whether it is finished stops reasoning about whether it is finished.

None of this is a trick to make a model think less. It is a set of decisions that take the maze out of the model's way. A shorter route is not a weaker walker. It is a better airport.

## Why less thinking is good news

There are four reasons to care about a 78% drop in reasoning tokens, and only the first one is the bill.

**It costs less.** On this task, the median run cost $0.0161 with Ogcode and $0.0402 with opencode, 60.1% less. Thinking tokens are billed, and they add up fastest on the tasks where the agent is unsure of itself, which are exactly the hard tasks where you least want the budget vanishing.

**It is faster.** The median task took 100.1 seconds with Ogcode and 291.4 seconds with opencode. A model cannot act while it is still deliberating. The time is in the thinking before the action, so less thinking means the answer arrives sooner.

**There are fewer chances to wander off.** The run took 18 turns and 53 tool calls with Ogcode, against 41 turns and 61 tool calls with opencode. A long run is not only expensive. It is more places for a wrong assumption to take root and get built on.

**There is more room for the hard part.** A model has a finite budget of deliberation. On an easy task, most of it is wasted on navigation. On a genuinely hard task, the agent that was not forced to spend its thinking on the environment has more of it left for the problem that actually deserved it.

This is why the result is not "our model is smarter". It is the same model, with the same effort setting. It is why the result is not "thinking is bad" either. Thinking is the job. The better question is what the model had to think about.

How much a harness can change this depends on the model. Some models deliberate a long time by default; others shorten their reasoning quickly when the environment becomes clearer. The harness is not a switch that turns thinking down. It is a variable that was previously left to chance, and it turns out to matter.

## What this does not prove

A post about its own benchmark should be careful about what the benchmark can say.

**It is one task, one model, three runs.** This is a sample, not a law of nature. The task is one repository with one kind of bug, on one model at one effort setting. Run a different task or a different model and the size of the gap will change. The direction is what we are claiming, and even the direction is from a single dated run we can reproduce.

**It is not an isolated test of one feature.** Several improvements to Ogcode landed in the same window and are all present in the build that was measured. We cannot say that a codebase map, or capped tool results, or the memory files, or compression accounts for the 78% on its own. The attribution is an explanation, not a measurement. The 8,922 against 40,628 is the measurement.

**We measured the count, not the thoughts.** The reasoning figure comes from the provider's usage numbers on the wire. We know how many tokens the model spent on its scratchpad. We do not have the scratchpad itself. The airport and the maze is our explanation of a number, not a transcript of what the model was thinking.

**It is not an accuracy claim.** Both agents solved every run, three out of three. On this task they were equally correct. What differed was how much deliberation it took to get there.

**The Ogcode index was built before the clock started.** Building the project index is not counted in the task time or cost, as the report notes. The comparison is of the task run, not of the setup around it.

The report has the full conditions, the per-run numbers and the cross-checks, so you can judge all of this yourself: [read the full report](https://github.com/prasenjeet-symon/ogcode/blob/main/benchmark/examples/ollama-quant-policy/report.md).

## The short route

A model will always think. You cannot turn that off, and you would not want to. What you can choose is how much of that thinking goes into finding the way and how much goes into the problem.

That is the bet behind Ogcode. Not a weaker model, and not a model prevented from thinking, but an environment with signs that agree, a map for the building, and a clear path to the exit. On one task, with one model, on one day in December, that came to 8,922 thinking tokens instead of 40,628, for the same answer, three times out of three.

The model did not get smaller. The route did.

> The goal is not a model that thinks less. It is a harness that gives it less to think about.
