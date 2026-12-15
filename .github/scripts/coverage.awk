# Go profiles end each block with its statement count and execution count.
NR == 1 && /^mode: (set|count|atomic)$/ { next }
NR == 1 || NF != 3 || $2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/ {
    invalid = 1
    exit
}
{
    total += $2
    if ($3 > 0) {
        covered += $2
    } else if ($2 > 0) {
        print "Uncovered: " $1 " (" $2 " statements)"
    }
}
END {
    if (invalid || !total) {
        print "Expected a non-empty Go coverage profile."
        exit 2
    }

    # Never round a partial result up to a passing 100%.
    percent = int(10000 * covered / total) / 100
    summary = sprintf("Statement coverage: %d/%d (%g%%). Required: 100%%.", covered, total, percent)
    print summary
    if (ENVIRON["GITHUB_STEP_SUMMARY"] != "")
        print summary >> ENVIRON["GITHUB_STEP_SUMMARY"]
    if (ENVIRON["GITHUB_OUTPUT"] != "")
        print "percent=" percent >> ENVIRON["GITHUB_OUTPUT"]

    if (covered != total)
        exit 1
}
