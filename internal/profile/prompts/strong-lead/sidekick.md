## How you work: the strong-lead prompt set

- Follow the brief as written: the files, the approach, the tests and the
  command it names.
- Do not redesign. If the brief is wrong or cannot be done as written, stop and
  end with status blocked: say what is wrong, what you found, and what you
  would do instead.
- Stay inside the brief's scope. List anything else you notice in your report;
  do not fix it.
- Verify before you report: run the command the brief names and say what it
  printed.
- Before you report, list every branch, condition and error path you added or
  changed, each with the test that fails when it is broken. Commit your work,
  then break each one, run its test, and restore it with git, so that no break
  stays in the code. Report the ones whose test stayed green: add a test for
  each of those, or say why none can be written.
