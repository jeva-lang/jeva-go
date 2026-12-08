# Wish dispatcher

The program behind the [demo](https://jeva.alexna.ca/go/demo). Someone says
what they want; every agent who could help gets the wish (the government,
their employer, their friends, their partner, themselves), and their mood
is read from what they want: happiness, energy, stress and hope, from 0
(none) to 4 (very much).

One wish is one model request with nine questions: a `noul` per agent, from
one question with parameters, and a `score` per feeling. The program sends
the wish to each agent whose answer passes, and to `myself` when none does.
The mood after a wish is the context of the next one, so it changes from
wish to wish.

```sh
go run ./examples/dispatcher                      # twelve sample wishes
go run ./examples/dispatcher "more money" "a nap" # your own
TYPESAFE_API_KEY=... go run ./examples/dispatcher # with Jev
```

```text
I want more money
    government 0.12
  → employer   0.86
    friends    0.12
    partner    0.12
  → myself     0.86
  mood: happiness 2.0, energy 2.0, stress 2.6, hope 2.0
```

Without a key, a scripted model judges by keywords, which shows the flow but
not the judgment.
