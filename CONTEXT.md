# FastTableViewer

A terminal viewer for tables. These are the words for what a user sees and does to a table, used the same way in code, tests, docs and issues.

## Language

### Arranging a table

**Filter**:
A condition on one column that hides the rows failing it. A column has at most one, and a row must pass them all.

**Sort**:
The one column and direction the rows are ordered by. It stays in force until another sort replaces it, whatever is filtered or still loading.
_Avoid_: Order, ranking

**Match**:
A cell that satisfies the current search.
_Avoid_: Result, hit

### Columns

**Screen column**:
A column's position among the columns now shown, counting from the left. It changes when columns are hidden or shown.
_Avoid_: Display column, visible column

**File column**:
A column's position in the data as loaded, whether or not it is shown. It is the number the column picker lists and `--columns` takes.
_Avoid_: Source column, original column

### Values

**Missing value**:
A cell that carries no value: blank, or `NA`, `N/A`, `NaN` or `null` in any mix of capitals. The same spellings count in every column.
_Avoid_: Empty, invalid

### Telling the user

**Message**:
A short report in the footer of what the user's last action did.
_Avoid_: Status

**Notice**:
An error that takes the whole footer until the user acts.
_Avoid_: Alert, warning
