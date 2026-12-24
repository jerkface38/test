# The Map

A Map says, for every piece of something made of connected parts: what it does, why it's done
this way, what the other ways are, what it touches, what could break, and how we know it works.
Read it before changing something, update it after.

`codemap` builds it from two things: the code itself, and a notes file with the words.

    cd code-map && go build -o /tmp/codemap .
    /tmp/codemap <project folder> maps/<project>.md "Code Map - <Name>.html" "Code Map - <Name> - for Claude.md"

- It refuses to build when a file isn't on the Map, a chunk can't be found or a field is empty.
- It marks every chunk whose code changed since its notes were checked. Read those again, fix the
  words, then run it with `-accept`.
- What touches what comes from the code: Go through its type checker, page code and Python (inside one file only, so far) by
  name, a page to its program by the addresses it asks for.

## The notes file

    # Name of the project
    about: one or two sentences

    ## problems
    ### P1 | title | high, medium or low | how it was shown (a test, or only reading)
    What happens, in plain words.
    fix: what would fix it

    ## file: rec.go
    group: engine
    ### Name of a chunk (unique in the whole Map)
    at: the start of its first line, exactly as in the file (the file's first chunk always begins at line 1)
    does: / why: / others: / breaks: / proof: / notice: / again:
    link: Name of another chunk | a link the code doesn't show
    problem: P1, P2

`proof:` or `again:` straight under `## file:` counts for every chunk in that file.

## Rules for the words

- Read the code first. Never write a chunk from its name alone.
- Plain words: the reader directs the work and doesn't read code.
- `why`: when the reason isn't known, start with "Probably".
- `proof`: name the test, or say it isn't tested. Never "works" without how we know.
- A problem goes in as shown by a test only if a test showed it. Otherwise: "from reading the code".
- Suspects that turn out to be fine are worth a sentence too, so nobody chases them again.
