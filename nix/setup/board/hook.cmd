# nixy: when the lab has staged bvf/ci.scr, delete it and run it; it
# boots a test kernel.  Deleting it first means a job runs once, and a
# board that hangs in a test kernel boots Linux after a power cycle.
if load mmc 0:${distro_bootpart} ${scriptaddr} bvf/ci.scr; then
	if fatrm mmc 0:${distro_bootpart} bvf/ci.scr; then
		source ${scriptaddr}
	else
		echo nixy: cannot remove bvf/ci.scr, not running it
	fi
fi
echo nixy: booting Linux
