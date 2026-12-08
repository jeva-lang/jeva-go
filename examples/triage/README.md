# Support triage

A support inbox. Upset customers go to a person at once; billing and
shipping questions get a reply drafted by a service that sees the
customer's orders; anything else, or a topic the model is not sure of, goes
to a person.

It shows:

- a Go struct as the message body: it becomes the record `{ customer, text }`;
- a data source backed by a Go map, returning Go values;
- a service that reads its argument with `jeva.FromValue`;
- a choice with a confidence threshold, and its `unsure` branch;
- `Handle`, which waits for the run and returns what it emitted;
- four workers, with the customer as the ordering key;
- testing a program with `mock.New` (`main_test.go`).

```text
reply  "About \"I was charged twice for order 1042.\": you have 2 orders; we are looking into it."
reply  "About \"Where is my package? It has been two weeks.\": you have 2 orders; we are looking into it."
people {"why":"upset","customer":"c-23","text":"This is the third time!!! Cancel my account."}
people {"why":"unsure of the topic","customer":"c-23","text":"Do you sell gift cards?"}
```
