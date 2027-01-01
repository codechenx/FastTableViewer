# Fast Table Viewer for Terminal

**A fast, feature-rich CSV/TSV/Excel/delimited file viewer for the command line**

![test](https://github.com/codechenx/FastTableViewer/workflows/test/badge.svg)
[![Coverage Status](https://coveralls.io/repos/github/codechenx/FastTableViewer/badge.svg?branch=main)](https://coveralls.io/github/codechenx/FastTableViewer?branch=main)
[![GitHub license](https://img.shields.io/github/license/codechenx/FastTableViewer.svg)](https://github.com/codechenx/FastTableViewer/blob/master/LICENSE)
[![GitHub release](https://img.shields.io/github/release/codechenx/FastTableViewer.svg)](http://GitHub.com/codechenx/FastTableViewer/releases)


<p align="center">
   <img src="data/icon_transparent.png"  style="width:200px;" alt="ftv icon"/>
</p>


## Demo

[![asciicast](https://asciinema.org/a/C1MPA6TB5h68NYYJXogCigSr2.svg)](https://asciinema.org/a/C1MPA6TB5h68NYYJXogCigSr2)

## Table of Contents

- [Features](#features)
- [Installation](#installation)
  - [Quick Install (Linux/macOS)](#quick-install-linuxmacos)
  - [Package Managers](#package-managers)
  - [Build from Source](#build-from-source)
- [Quick Start](#quick-start)
- [Command Line Flags](#command-line-flags)
- [Key Bindings](#key-bindings)
- [Features in Detail](#features-in-detail)
  - [Excel workbooks](#excel-workbooks)
  - [Progressive Loading](#progressive-loading)
  - [Data Types and Sorting](#data-types-and-sorting)
  - [Statistics and Visualization](#statistics-and-visualization)
  - [Search](#search)
  - [Column Filter](#column-filter)
  - [Column width](#column-width)
  - [Row viewer](#row-viewer)
- [Filter Operators Guide](FILTER_OPERATORS.md)
- [Advanced Examples](#advanced-examples)
  - [Biological Data Formats](#biological-data-formats)

## Features

ftv brings spreadsheet-like functionality to your terminal with vim-inspired controls.

- **Spreadsheet interface** - Navigate and view tabular data with frozen headers
- **Smart parsing** - Automatically detects delimiters (CSV, TSV, custom separators) and reads quoted fields that hold line breaks
- **Excel workbooks** - Open `.xlsx` and `.xlsm` files and switch between sheets
- **Progressive loading** - Start viewing large files immediately while they load
- **Gzip support** - Read compressed files directly
- **Powerful search** - Find text across all cells with highlighting and regex pattern matching support
- **Advanced filtering** - Filter rows with complex regex queries
- **Flexible sorting** - Sort by any column with intelligent type detection
- **Row viewer** - Read complete records with wrapped values
- **Statistics & plots** - View column statistics with visual distribution charts
- **Vim keybindings** - Navigate naturally with h/j/k/l and more
- **Mouse support** - Click to select cells, scroll with mouse wheel, interact with dialogs
- **Pipe support** - Read from stdin for seamless integration with shell pipelines


## Installation

### Recommended: Install Script (Linux/macOS)

```bash
curl -sSL https://raw.githubusercontent.com/codechenx/FastTableViewer/master/install.sh | bash
sudo mv ftv /usr/local/bin/
```


### Package Managers

**macOS (homebrew)**

```bash
brew tap codechenx/tap
brew install codechenx-ftv
```

**Debian/Ubuntu (.deb)**

```bash
# Download from releases page
wget https://github.com/codechenx/FastTableViewer/releases/download/v0.9.3/FastTableViewer_0.9.3_linux_amd64.deb
sudo dpkg -i FastTableViewer_*.deb
```

**CentOS/Fedora (.rpm)**

```bash
# Download from releases page
wget https://github.com/codechenx/FastTableViewer/releases/download/v0.9.3/FastTableViewer_0.9.3_linux_amd64.rpm
sudo rpm -i FastTableViewer_*.rpm
```

**Arch Linux (AUR)**

```bash
yay -S ftv-bin
```

**Snap (Linux)**

[![Get it from the Snap Store](https://snapcraft.io/static/images/badges/en/snap-store-white.svg)](https://snapcraft.io/codechenx-tv)

```bash
sudo snap install codechenx-tv
sudo snap alias codechenx-tv ftv
```

**Go Install**

```bash
go install github.com/codechenx/FastTableViewer/cmd/ftv@latest
```


### Manual Download

Download pre-built binaries from [releases](https://github.com/codechenx/FastTableViewer/releases) for:
- Linux (x86_64, ARM, ARM64)
- macOS (Intel, Apple Silicon)
- Windows (x86_64, i386)

### Build from Source

Requires Go 1.21 or later:

```bash
git clone https://github.com/codechenx/FastTableViewer.git
cd FastTableViewer
go build -ldflags="-s -w" -o ftv
```

## Quick Start

View a CSV file:

```bash
ftv data.csv
```

View a TSV file (tab-separated):

```bash
ftv data.tsv
```

View an Excel workbook, starting on a particular sheet if you like:

```bash
ftv report.xlsx
ftv report.xlsx --sheet Q2
```

Read from stdin:

```bash
cat data.csv | ftv
ps aux | ftv
```

If you name a file, ftv opens it and leaves stdin alone, so it also works inside scripts and loops. Use `-` to name stdin.

Specify a custom delimiter:

```bash
ftv data.txt -s "|"
```

View only specific columns:

```bash
ftv data.csv --columns 1,3,5
```

Skip header lines (e.g., for VCF files):

```bash
ftv file.vcf --skip-prefix "##"
```

## Command Line Flags

**Syntax:** `ftv [FILE] [flags]`

| Flag | Short | Description |
|------|-------|-------------|
| `--separator` | `-s` | Delimiter, a single character (use `\t` for tab) |
| `--sheet` | | Excel sheet to open first, by name or number (default: the first visible one) |
| `--lines` | `-n` | Display only first N lines |
| `--skip-prefix` | | Skip lines starting with prefix (comma-separated) |
| `--skip-lines` | | Skip first N lines |
| `--columns` | | Initially show only specified columns (comma-separated) |
| `--hide-columns` | | Initially hide specified columns (comma-separated) |
| `--freeze` | `-f` | Freeze mode: `-1`=none, `0`=row+col, `1`=row only, `2`=col only |
| `--strict` | | Strict mode: fail on missing/inconsistent data |
| `--async` | | Progressive rendering while loading (default: `true`) |
| `--help` | `-h` | Show help |
| `--version` | `-v` | Show version |

**Examples:**

```bash
# Use custom delimiter
ftv data.txt -s ","

# View only columns 1, 3, and 5
ftv data.csv --columns 1,3,5

# Skip lines starting with "#"
ftv data.txt --skip-prefix "#"

# Disable header freezing
ftv data.csv -f -1

# Disable async loading for slow systems
ftv large.csv --async=false
```

## Key Bindings

ftv uses vim-inspired keybindings for intuitive navigation.

### Navigation

| Key | Action |
|-----|--------|
| `h` / `←` | Move left |
| `l` / `→` | Move right |
| `j` / `↓` | Move down |
| `k` / `↑` | Move up |
| `w` | Jump to next column |
| `b` | Jump to previous column |
| `gg` | Go to first row |
| `G` | Go to last row |
| `0` | Go to first column |
| `$` | Go to last column |
| `Ctrl-d` | Page down (half page) |
| `Ctrl-u` | Page up (half page) |

### Operations

| Key | Action |
|-----|--------|
| `/` | Search |
| `n` | Next search result |
| `N` | Previous search result |
| `Esc` | Clear search highlighting / Close dialogs |
| `f` | Filter by column |
| `r` | Remove filter for current column |
| `c` | Choose visible columns |
| `x` | Hide the current column |
| `s` | Sort ascending |
| `S` | Sort descending |
| `t` | Toggle column type (String → Number → Date) |
| `W` | Toggle the current column's width limit |
| `i` | Show column statistics |
| `Tab` / `Shift-Tab` | Next / previous sheet of an Excel workbook |
| `o` | List the sheets of an Excel workbook |
| `Enter` | Read the full row with wrapped values |
| `?` | Show help |
| `Esc` | Close dialogs / clear search |
| `q` | Quit |

### Mouse Support

| Action | Behavior |
|--------|----------|
| **Left Click** | Select cell at click position |
| **Scroll Wheel Up** | Scroll up one row |
| **Scroll Wheel Down** | Scroll down one row |
| **Click on Buttons** | Activate buttons in dialogs (Search, Filter, Stats) |
| **Click on Checkboxes** | Toggle checkboxes in forms (e.g., "Use Regex") |

**Note:** Mouse support works in most modern terminals. If your terminal doesn't support mouse events, you can still use keyboard navigation exclusively.

## Features in Detail

### Column visibility

Press `c` to choose which columns appear in the table. Use the arrow keys or `j` and `k` to move through the list. Press Space to toggle a column or Enter to apply the selection. Press Esc or `q` to cancel. Press `x` in the table to hide the current column. At least one column must remain visible.

The picker shows each column's original number and name. Hidden columns keep their values, data types, and active filters. The footer shows the hidden count when there is room for it, and the picker marks columns with active filters. Search visits visible columns only.

`--columns` and `--hide-columns` set the initial visibility. They affect only the display. ftv keeps all fields in memory, including fields read from a pipe. Use `c` to restore hidden columns without reloading the input.

### Excel workbooks

ftv opens `.xlsx` and `.xlsm` files. When a workbook has several sheets, their names appear under the table. Press `Tab` or `Shift-Tab` to move between them, or `o` to choose from a list. Each sheet keeps its own filters, search, sort order, hidden columns, and cursor position.

A sheet loads the first time you visit it. You can leave while it loads, and it finishes in the background. `Tab` passes over sheets hidden in Excel. The `o` list marks them `(hidden)` and can open them.

ftv shows the value a cell holds rather than its formatting, so columns sort and summarize correctly:

| In Excel | In ftv |
|----------|--------|
| Dates and times | `2024-10-17`, `2024-10-17 15:30:00`, `15:30:00` |
| Durations, and times formatted with fractions of a second | `160:00:00`, `00:01:23.46` |
| `$1,204.50`, `12.5%` | `1204.5`, `0.125` |
| `00501`, formatted as `00000` | `00501` |
| Formulas | The result Excel last saved |

`--lines`, `--skip-lines`, `--skip-prefix`, and `--freeze` apply to every sheet. `--skip-lines` counts from Excel's row 1, blank rows included: if the header is in row 4, use `--skip-lines 3`. `--columns` and `--hide-columns` apply to the first sheet you open. `--separator` and `--strict` have no effect.

ftv cannot open old `.xls` files, `.xlsb` files, or password-protected workbooks. It cannot read a workbook from a pipe.

### Progressive Loading

Start viewing large files instantly without waiting for them to fully load. The UI appears immediately and updates as data streams in.

```bash
# Default behavior - UI appears instantly
ftv huge_dataset.csv

# Disable if you prefer traditional loading
ftv huge_dataset.csv --async=false
```

**Progress indicators:**
- Files show percentage: `Loading... 45.2%` → `Loaded 1,000,000 rows`
- Pipes show row count: `Loading... 5,234 rows` → `Loaded 10,000 rows`
- Updates at 50 FPS for smooth rendering
- What a key did is shown for three seconds or until the next key, then the progress returns

**Working while it loads:**
- A filter shows matching rows as they arrive. If nothing matches by the end of the load, ftv removes the filter and says so.
- A sort puts the rows loaded so far in order. Rows that arrive later go to the bottom, and everything is sorted once the load ends.
- Column types are guessed from the rows so far and corrected at the end. A type you set with `t` stays.

### Data Types and Sorting

ftv automatically detects column types and provides intelligent sorting.

**Type Detection:** When loading data, ftv analyzes each column to determine if it contains strings, numbers, or dates using a 90% confidence threshold.

**Missing values:** Blank cells and `NA`, `N/A`, `NaN` and `null`, in any mix of capitals, count as missing. Type detection, comparisons and statistics leave them out.

**Manual Type Toggle:** Press `t` to cycle through types for the current column:
- String → Number → Date → String
- A filter or sort on the column is applied again under the new type. If the filter then matches nothing, ftv removes it and says so.

**Sorting Behavior:**
- A sort stays in force when you add or remove filters, until you sort again.
- **Strings:** Alphabetical order
- **Numbers:** Numeric order (supports integers, floats, scientific notation, thousands separators)
- **Dates:** Chronological order (supports ISO-8601, US format, EU format, and more)
- In number and date columns, and in columns of clock times, missing and unreadable values go last in both directions.

**Day or month first:** `03/04/2024` can be either. ftv reads a whole column one way: day first if the first date that fits only one order has the day first, such as `25/12/2023`, and month first otherwise.

### Statistics and Visualization

Analyze your data with comprehensive statistics and modern ASCII plots.

**View Statistics:** Press `i` on any column to open an interactive statistics dialog that displays:

**For numeric columns:**
- Summary stats: count, min, max, range, sum
- Central tendency: mean, median, mode
- Dispersion: standard deviation, variance
- Quartiles: Q1, Q2, Q3, and IQR
- **Visual distribution:** Histogram plot showing data distribution

**For categorical/string columns:**
- Total values, unique values, missing/empty count (each spelling of a missing value still has its own line below)
- Frequency distribution with percentages
- **Visual distribution:** Bar chart of top 15 most frequent values

**Important:** When column filters are active, statistics are calculated **only on the filtered/visible data**, not the entire dataset. The dialog title will indicate when statistics are based on filtered data and show the number of active filters.

The statistics dialog features a split-pane layout with numerical stats on the left and a bar chart on the right.

### Search

Find text anywhere in your table with full highlighting support and powerful regex pattern matching.

**How to search:**

1. Press `/` to open the search dialog
2. Type your search term.
3. **Optional:** Press Tab to navigate to the checkboxes, then Space to enable:
    - **Use Regex**: for pattern matching with regular expressions.
    - **Case Sensitive**: for case-sensitive matching.
4. Press Enter to execute the search. If the pattern is not valid, the dialog stays open and its title says what is wrong.
5. Navigate results with `n` (next) and `N` (previous).
6. Press `Esc` to clear highlighting.

**Search Modes:**

- **Plain Text (default):** Case-insensitive substring matching. Enable `Case Sensitive` for exact matching.
- **Regex:** Full regular expression support. By default, regex is case-insensitive. Enable `Case Sensitive` for case-sensitive regex matching.

**Navigation in Search Dialog:**
- Type your search query in the text field.
- Press `Tab` to move between the search field, checkboxes, and buttons.
- Press `Space` or `Enter` to toggle a checkbox when it is focused.
- Press `Enter` in the text field or on `Search` to execute the search.
- Press `Esc` to cancel and close the dialog.

**Visual feedback:**
- Current match: bright cyan highlight
- Other matches: gray highlight
- Footer shows position: `Match 3/12` or `regex matches 3/12`

**Example:**
```
# Simple text search (case-insensitive)
/ → type "error" → Enter → n → n → N → Esc

# Case-sensitive text search
/ → check "Case Sensitive" → type "Error" → Enter

# Regex search examples
/ → check "Use Regex" → type "^ERROR" → Enter     # Lines starting with ERROR (case-insensitive)
/ → check "Use Regex" and "Case Sensitive" → type "^Error" → Enter # Lines starting with Error (case-sensitive)
/ → check "Use Regex" → type "\\d{4}-\\d{2}-\\d{2}" → Enter     # Date patterns (YYYY-MM-DD)
/ → check "Use Regex" → type "user(name)?" → Enter           # Match "user" or "username"
/ → check "Use Regex" → type "error|warning|critical" → Enter # Match any of these words
/ → check "Use Regex" → type "@.*\\.(com|org)$" → Enter       # Email domains ending in .com or .org
```

**Common Regex Patterns:**

| Pattern | Description | Example Match |
|---------|-------------|---------------|
| `^start` | Match at beginning of cell | `^Error` matches "Error: failed" |
| `end$` | Match at end of cell | `\\.txt$` matches "file.txt" |
| `\\d+` | Match one or more digits | `\\d+` matches "123" |
| `\\w+@\\w+\\.\\w+` | Match email pattern | Matches "user@example.com" |
| `word1\\|word2` | Match either word (OR) | `success\\|complete` matches either |
| `[A-Z]+` | Match uppercase letters | `[A-Z]{3}` matches "USA" |
| `.*` | Match any characters | `start.*end` matches "start...end" |
| `\\s+` | Match whitespace | `\\s{2,}` matches 2+ spaces |

**Note:** For case-insensitive regex search, the `(?i)` flag is automatically added to your pattern. For case-sensitive regex, this flag is omitted.

### Column Filter

Show only rows where specific columns match your criteria. **Supports filtering on multiple columns simultaneously**.

**How to filter:**

1. Navigate to the column you want to filter
2. Press `f` to open the filter dialog
3. Use the dropdown to select an operator (e.g., `contains`, `equals`, `regex`, `>`).
4. Enter the value to filter by.
5. Optionally, check the `Case Sensitive` box.
6. Press Enter to apply the filter. If the pattern is not valid, the dialog stays open and its title says what is wrong.
7. **Repeat on other columns to add more filters**
8. Press `r` on a filtered column to remove that column's filter

**Multi-Column Filtering:**

- Apply filters to **multiple columns** by pressing `f` on each column and entering criteria
- All filters are combined with AND logic (rows must match all active filters)
- Each column can have different filter criteria including operators
- Press `f` on a filtered column to edit or remove its filter (empty query removes the filter)
- The footer shows how many rows match, such as `12 of 3,000×8`
- Filtered column headers display 🔎 icons with orange background

**Operators:**

| Operator | Description |
|---|---|
| `contains` | Matches cells containing the term |
| `equals` | Matches cells that are exactly the term |
| `starts with` | Matches cells that start with the term |
| `ends with` | Matches cells that end with the term |
| `regex` | Matches cells based on a regular expression |
| `>` | Numeric: greater than (number columns only) |
| `<` | Numeric: less than (number columns only) |
| `>=` | Numeric: greater than or equal (number columns only) |
| `<=` | Numeric: less than or equal (number columns only) |

**Key Features:**
- **Numeric operators** (`>`, `<`, `>=`, `<=`): Only work on numeric and date columns (automatically detected). Perform numeric comparisons instead of text matching.
- **Regex**: Provides the full power of regular expressions for complex pattern matching.
- **Case-Insensitive by default**: All string-based comparisons are case-insensitive unless the `Case Sensitive` box is checked.
- **Visual indicator**: Filtered column headers show 🔎 icons and an orange background

**Examples:**

```bash
# Simple filter - partial match
Navigate to "Status" column → f → select 'contains' → type "pending" → Enter
# Result: Matches "Pending", "Pending Review", etc.

# Exact match filter
Navigate to "Status" column → f → select 'equals' → type "active" → Enter
# Result: Rows where Status is exactly "active" (case-insensitive)

# Regex filter
Navigate to "Email" column → f → select 'regex' → type "^.+@gmail\.com$" → Enter
# Result: Rows where Email ends with "@gmail.com"

# Numeric comparison - greater than
Navigate to "Age" column → f → select '>' → type "30" → Enter
# Result: Rows where Age is greater than 30

# Multi-column filtering
Navigate to "City" column → f → select 'equals' → type "New York" → Enter
Navigate to "Department" column → f → select 'contains' → type "Engineering" → Enter
# Result: Rows where City is "New York" AND Department contains "Engineering"

# Edit existing filter
Navigate to filtered column → f → modify operator/value → Enter
# Or enter empty text to remove that column's filter

# Remove a specific filter
Navigate to filtered column → Press r
# Result: That column's filter removed, other filters remain
```

**Visual Feedback:**
- When a filter is active, the filtered column header displays 🔎 icons and an orange background
- A dedicated **filter strip** appears above the main footer showing the active filter on the current column.
- Filter strip format: `🔎 Filter Active: [Column Name] operator "query"  |  2 filters total  |  Press 'r' to remove this filter`
- On a column without a filter, the strip says how many filters are active
- Press `r` to clear the filter and return to normal view


### Column width

The table displays one line per record and truncates long values. A column with long values shows 48 characters, and more if the other columns leave room. `W` limits the current column to 50 characters, which gives that room back, and pressing it again removes the limit.

Press `Enter` to read complete values in the row viewer.

### Row viewer

Select a cell and press `Enter` to read the record's complete values. The viewer opens at the selected field and wraps text to the terminal width. It preserves line breaks and does not truncate values.

Control characters other than line feeds and tabs appear as escape sequences, such as `\a` and `\x1b`. The stored values remain unchanged.

Use `j` and `k`, the arrow keys, or Page Up and Page Down to scroll. Press `n` for the next record or `p` for the previous record in the current filtered and sorted order. Press `Esc` or `q` to return to that record in the table.

If you open the viewer from a header, it starts at the first data record. With no header, the fields are named `Column 1`, `Column 2`, and so on.

## Advanced Examples

### Biological Data Formats

ftv handles common bioinformatics file formats with comment/header prefixes.

**VCF files:**
```bash
# Skip VCF metadata lines
ftv sample.vcf --skip-prefix "##"
ftv sample.vcf.gz --skip-prefix "##"
```

**QIIME OTU tables:**
```bash
ftv otu_table.txt --skip-prefix "# "
```

**MAF (Mutation Annotation Format):**
```bash
ftv mutations.maf --skip-prefix "#"
```

**Interval lists:**
```bash
# Skip SAM header lines
ftv intervals.interval_list --skip-prefix "@HD","@SQ"

# Or skip all @ lines
ftv intervals.interval_list --skip-prefix "@"
```

**BED files with headers:**
```bash
ftv peaks.bed --skip-prefix "track","browser"
```

### General Examples

**Large log files:**
```bash
# View first 1000 lines only
ftv app.log -n 1000

# Skip timestamp lines
ftv app.log --skip-prefix "2024"
```

**CSV with specific columns:**
```bash
# Show only columns 1, 3, and 5
ftv data.csv --columns 1,3,5

# Hide sensitive columns 2 and 4
ftv data.csv --hide-columns 2,4
```

**Pipeline integration:**
```bash
# View process list
ps aux | ftv

# View git log as table
git log --pretty=format:"%h,%an,%ar,%s" | ftv -s ","

# Parse JSON with jq, view as table
cat data.json | jq -r '.[] | [.id, .name, .value] | @csv' | ftv
```

**Custom delimiters:**
```bash
# Pipe-separated
ftv data.txt -s "|"

# Semicolon-separated
ftv data.txt -s ";"

# Columns lined up with several spaces
tr -s " " < data.txt | ftv -s " "
```

---

## Tips and Tricks

- **Large files?** Let async loading work its magic - the UI appears instantly
- **Can't find data?** Use `/` to search across all cells
- **Too many columns?** Use `--columns` to show only what you need
- **Long text?** Press `Enter` to read the complete record
- **Wrong sort order?** Press `t` to change the column type, which sorts the column again
- **Complex filtering?** Filter several columns to require all of them, or use the `regex` operator for alternatives, such as `error|warning`
- **Need insights?** Press `i` for comprehensive statistics with visual plots - histograms for numeric data, frequency charts for categorical data
- **Prefer mouse?** Click cells to select them, use scroll wheel to navigate, and click buttons in dialogs

## License

Apache License - see [LICENSE](LICENSE) file for details.
