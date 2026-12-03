---
paths:
  - "**/*_test.*"
  - "**/*.test.*"
  - "**/*.spec.*"
  - "**/test_*.py"
  - "**/conftest.py"
  - "**/__tests__/**"
  - "**/tests/**"
  - "**/test/**"
---

# Tests

- A test runs at the same time as the other tests. Where the test runner
  runs a test alone until the test asks for parallel, ask (Go:
  `t.Parallel()`). A test runs alone only when it changes what the whole
  process shares (an environment variable, the working folder, a
  package-level variable), or when the code under test has a time limit
  that a loaded machine can miss. Such a test says why in a comment.
- A test does not swap a package-level variable or a module's function to
  give the code a value. Change the code so that it takes the value as a
  parameter or a field, and give the test's value there.
