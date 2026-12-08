# Live updates

An app that watches its source folder. The program is edited twice while
the app runs: a good edit goes live once running messages have finished,
and a broken edit is reported while the previous version keeps serving.

```text
first version:  Hello, Ada
reloaded:       [main.jeva] changed
second version: Good morning, Ada
not reloaded:   main.jeva:3:30: expected an expression, found "}"
still second:   Good morning, Ada
```

Writers should replace files atomically, as `write` does here: write a
temporary file, then rename it.
