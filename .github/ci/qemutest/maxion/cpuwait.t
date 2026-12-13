# 9maxioncpuwait as a cpu server: factotum takes the keys from the boot
# file system's /lib/nvram without asking on the console.  With no
# interface to configure, the cpuwait method fails and bootrc prompts
# again.
CPU=rv64,svpbmt=false,zicbom=false,sstc=false
APPEND='console=0 *soc=maxion *ncpu=1 *uartpoll=1 service=cpu nobootprompt=cpuwait'
script() {
	cat <<'X'
wantnot "authid" "bootargs is"
send "!rc\r"
want "% "
has {cat /dev/hostowner} "glenda"
has {echo $nvram} "/lib/nvram"
has {mount /srv/factotum /mnt && cat /mnt/factotum/ctl} "dom=front" "user=glenda"
X
}
