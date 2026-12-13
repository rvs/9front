# a process readied for an idle hart wakes it: four copies of a fork
# loop, each wired to its own hart, take about twice as long as one,
# not a hundred times, each fork waiting for clock ticks
SMP=4
script() {
	cat <<'X'
rc
# Reading /dev/random first waits out the randomseed kproc: while it
# runs, idle harts spin instead of sleeping and miss no wakeups.  Fork
# 20 times wired to hart 0, then 4 copies of that at once, each wired to
# its own hart, three times: the copies must take less than ten times as
# long as one.
run {dd -if /dev/random -of /dev/null -bs 8 -count 1 >[2]/dev/null}
run {fn fk { for(i in 1 2 3 4) for(j in 1 2 3 4 5) @{ x=$i } }}
run {fn on { rfork e; bh=$1 bf=$2 rc -c 'echo wired $bh >/proc/$pid/ctl; $bf' }}
run {fn all { for(h in 0 1 2 3) { on $h fk & }; wait }}
run {fn t { x=`{cat /dev/time}; echo $x(2) }}
run {fn w { echo `{t; on 0 fk; t; all; t} }}
has {{w; w; w} | awk '{ r = ($3-$2)/($2-$1); print "ratio", r; if(r > m) m = r } END { if(m < 10) print "forks scale" }'} "forks scale"
X
}
