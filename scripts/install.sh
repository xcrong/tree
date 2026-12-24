#!/bin/sh
# TreeAgent 一行安装（macOS / Linux）：
#   curl -fsSL https://update.tree.xcrong.me/install.sh | sh
# 脚本与产物都走自建镜像 update.tree.xcrong.me（Cloudflare Worker 边缘缓存，workers/tree-update），
# 镜像不可用时自动回退 GitHub 直连。
# 装出来的命令名是 ta（release 资产仍叫 tree-<os>-<arch>），避开系统自带的 tree 命令。
# 可选环境变量：TREE_INSTALL_DIR 指定安装目录（默认 /usr/local/bin 可写则用它，否则 ~/.local/bin）。
#
# 终端里（stdout 是 TTY 且 TERM≠dumb）会清屏播一段像素树生长动画（scripts/brand-grid.mjs 的
# oak-brand 网格 + tree 字标），下载带渐变进度条与旋转指示，真彩色取 BRAND.md 色表；无 TTY
# （CI / 重定向）退回纯文本。整套动画是纯 POSIX sh，不依赖额外工具。
set -eu

REPO="xcrong/tree"
MIRROR="https://update.tree.xcrong.me/download/latest"
BASE="https://github.com/${REPO}/releases/latest/download"

ESC=$(printf '\033')

# 这些在 trap 清理和出错路径里也会用到，先给默认值（setup_style 之后再覆盖成彩色）。
reset='' bold='' dim='' red='' yellow='' green=''
leaf_hi='' leaf_mid='' leaf_lo='' moss='' wood_hi='' wood_mid='' wood_lo=''
wm_hi='' wm_mid='' wm_lo='' flash=''
tick='✓' cross='✗' full='#' empty='-' block='##' wblock='#'
frames=4 fancy=0
anim_pid='' cursor_hidden=0 tmp=''

fail() {
	if [ "$cursor_hidden" = 1 ]; then
		printf '\r%s[K%s[?25h' "$ESC" "$ESC" >&2
		cursor_hidden=0
	fi
	printf '%s%s%s %s\n' "$red" "$cross" "$reset" "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "$anim_pid" ]; then
		kill "$anim_pid" 2>/dev/null || true
		wait "$anim_pid" 2>/dev/null || true
	fi
	if [ "$cursor_hidden" = 1 ]; then
		printf '\r%s[K%s[?25h' "$ESC" "$ESC"
	fi
	if [ -n "$tmp" ]; then
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT INT TERM

nap() { sleep "$1" 2>/dev/null || true; }

terminal_supports_unicode() {
	locale="${LC_ALL:-${LC_CTYPE:-${LANG:-}}}"
	case "$locale" in
	*UTF-8* | *utf-8* | *UTF8* | *utf8*) return 0 ;;
	esac
	case "${TERM_PROGRAM:-}" in
	Apple_Terminal | iTerm.app | vscode | WezTerm) return 0 ;;
	esac
	return 1
}

# 色表取 scripts/brand-grid.mjs（BRAND.md §5）：冠部用深色版叶三档、树干木三档，字标用木三档
# （木三档对纸 #fafafa / 墨 #0e1310 都 ≥3:1，任意终端底色可读）；进度条尾迹由叶亮收到苔绿。
setup_style() {
	if [ -t 1 ] && [ "${TERM:-}" != dumb ]; then
		fancy=1
		reset="${ESC}[0m"
		bold="${ESC}[1m"
		dim="${ESC}[2m"
		leaf_hi="${ESC}[38;2;163;204;169m"  # #a3cca9
		leaf_mid="${ESC}[38;2;130;178;141m" # #82b28d
		leaf_lo="${ESC}[38;2;95;138;106m"   # #5f8a6a
		moss="${ESC}[38;2;76;122;87m"       # #4c7a57
		wood_hi="${ESC}[38;2;176;139;95m"   # #b08b5f
		wood_mid="${ESC}[38;2;138;107;70m"  # #8a6b46
		wood_lo="${ESC}[38;2;95;74;49m"     # #5f4a31
		wm_hi="${ESC}[38;2;171;135;93m"     # #ab875d
		wm_mid="${ESC}[38;2;151;117;75m"    # #97754b
		wm_lo="${ESC}[38;2;125;95;63m"      # #7d5f3f
		flash="${ESC}[38;2;230;235;230m"    # #e6ebe6
		green="${ESC}[38;2;163;204;169m"
		red="${ESC}[31m"
		yellow="${ESC}[33m"
	fi
	if terminal_supports_unicode; then
		tick='✓'
		cross='✗'
		full='█'
		empty='░'
		block='██'
		wblock='█'
		frames=10
	fi
}

spin_frame() {
	if [ "$frames" -eq 10 ]; then
		case $(($1 % 10)) in
		0) printf '⠋' ;;
		1) printf '⠙' ;;
		2) printf '⠹' ;;
		3) printf '⠸' ;;
		4) printf '⠼' ;;
		5) printf '⠴' ;;
		6) printf '⠦' ;;
		7) printf '⠧' ;;
		8) printf '⠇' ;;
		*) printf '⠏' ;;
		esac
	else
		case $(($1 % 4)) in
		0) printf '-' ;;
		1) printf '\\' ;;
		2) printf '|' ;;
		*) printf '/' ;;
		esac
	fi
}

# --- 品牌像素资产 ---
# 16×16 oak-brand 网格（scripts/brand-grid.mjs 的 OAK_BRAND；空格分 16 行，每格画 2 字符宽保证
# 正方）。H/M/L 在冠部（y<12）是叶色三档、树干区是木色三档，W 为木中。
TREE_ROWS='......HHLL...... .....HHHHHL..... ....HHHHHMML.... ...HHHHHMMMML... ..HHHHHMMMMMML.. ..LHHHMMMMMMML.. ..LHHMMMMMMMML.. ..LHMMMMMMMMML.. ...LMMMMMMMML... ...LMMMMMMMML... ....LMMMMMML.... .....LMMMML..... .....HWWWWL..... ......HWWL...... ......HWWL...... ......HWWL......'

# 23×7 tree 字标（scripts/brand-grid.mjs 的 WORDMARK）：字形内列光影 col0=H、col1-3=W、col4=L。
word_row() {
	case "$1" in
	0) wrow='..#....................' ;;
	1) wrow='..#....###...###...###.' ;;
	2) wrow='#####.#...#.#...#.#...#' ;;
	3) wrow='..#...#.....#####.#####' ;;
	4) wrow='..#...#.....#.....#....' ;;
	5) wrow='..#...#.....#.....#....' ;;
	*) wrow='..###.#......###...###.' ;;
	esac
}

set_cell_color() {
	case "$1" in
	H)
		if [ "$2" -lt 12 ]; then cell_color="$leaf_hi"; else cell_color="$wood_hi"; fi
		;;
	M) cell_color="$leaf_mid" ;;
	L)
		if [ "$2" -lt 12 ]; then cell_color="$leaf_lo"; else cell_color="$wood_lo"; fi
		;;
	W) cell_color="$wood_mid" ;;
	*) cell_color='' ;;
	esac
}

# draw_logo <grow> <tw> <wcols>
#   grow  0..16：自底向上已长出的行数（16 = 整棵树长成）
#   tw    -1 = 不闪烁；≥0 为闪烁相位，叶子格按 x/y/相位散列点亮少量白闪
#   wcols 0..23：字标已揭示的列数（字标与树底 7 行对齐，右置两列间隔）
draw_logo() {
	grow=$1
	logo_tw=$2
	wcols=$3
	printf '%s[H' "$ESC"
	set -- $TREE_ROWS
	y=0
	for row in "$@"; do
		if [ $((15 - y)) -ge "$grow" ]; then
			printf '\n'
			y=$((y + 1))
			continue
		fi
		line='  '
		x=0
		r="$row"
		while [ "$x" -lt 16 ]; do
			ch=${r%"${r#?}"}
			r=${r#?}
			if [ "$ch" = '.' ]; then
				line="${line}  "
			else
				set_cell_color "$ch" "$y"
				c="$cell_color"
				case "$ch" in
				H | M | L)
					if [ "$logo_tw" -ge 0 ] && [ $(((x * 7 + y * 13 + logo_tw * 5) % 29)) -lt 2 ]; then
						c="$flash"
					fi
					;;
				esac
				line="${line}${c}${block}${reset}"
			fi
			x=$((x + 1))
		done
		if [ "$wcols" -gt 0 ] && [ "$y" -ge 9 ]; then
			line="${line}  "
			word_row $((y - 9))
			x=0
			wr="$wrow"
			while [ "$x" -lt "$wcols" ]; do
				wch=${wr%"${wr#?}"}
				wr=${wr#?}
				if [ "$wch" = '#' ]; then
					case $((x % 6)) in
					0) c="$wm_hi" ;;
					1 | 2 | 3) c="$wm_mid" ;;
					*) c="$wm_lo" ;;
					esac
					line="${line}${c}${wblock}${reset}"
				else
					line="${line} "
				fi
				x=$((x + 1))
			done
		fi
		printf '%s%s\n' "$line" "$reset"
		y=$((y + 1))
	done
}

# 开场动画：清屏 → 树自底向上长出 → 叶子闪两下 → 字标自左向右滑出。
play_logo() {
	cursor_hidden=1
	printf '%s[?25l%s[2J%s[H' "$ESC" "$ESC" "$ESC"
	g=0
	while [ "$g" -lt 16 ]; do
		g=$((g + 1))
		draw_logo "$g" -1 0
		nap 0.045
	done
	nap 0.12
	tw=0
	while [ "$tw" -lt 6 ]; do
		draw_logo 16 "$tw" 0
		tw=$((tw + 1))
		nap 0.09
	done
	w=3
	while [ "$w" -lt 23 ]; do
		draw_logo 16 "$tw" "$w"
		tw=$((tw + 1))
		w=$((w + 3))
		nap 0.035
	done
	draw_logo 16 "$tw" 23
	nap 0.3
	printf '%s[?25h' "$ESC"
	cursor_hidden=0
}

human_size() {
	if [ "$1" -ge 1000000 ]; then
		tenths=$((($1 + 50000) / 100000))
		printf '%d.%d MB' $((tenths / 10)) $((tenths % 10))
	else
		printf '%d kB' $((($1 + 500) / 1000))
	fi
}

# 进度条（宽 28）：已下载段领先端 1 格白闪，其后叶亮→叶中→叶暗→苔绿收束；未下载段暗色空槽。
draw_progress() { # <step> <got> <total> <label>
	step=$1
	got=$2
	total=$3
	label=$4
	width=28
	filled=$((got * width / total))
	[ "$filled" -le "$width" ] || filled=$width
	bar=''
	i=0
	while [ "$i" -lt "$width" ]; do
		if [ "$i" -lt "$filled" ]; then
			age=$((filled - 1 - i))
			case "$age" in
			0) c="$flash" ;;
			1 | 2) c="$leaf_hi" ;;
			3 | 4) c="$leaf_mid" ;;
			5 | 6) c="$leaf_lo" ;;
			*) c="$moss" ;;
			esac
			bar="${bar}${c}${full}${reset}"
		else
			bar="${bar}${dim}${empty}${reset}"
		fi
		i=$((i + 1))
	done
	printf '\r%s[K  %s%s%s %s %s%s%s %s%s%s' "$ESC" "$leaf_mid" "$(spin_frame "$step")" "$reset" "$bar" \
		"$bold" "$label" "$reset" "$dim" "$(human_size "$got") / $(human_size "$total")" "$reset"
}

# 拿不到总量（无 Content-Length）时的进度行：旋转指示 + 已下字节数。
draw_progress_unknown() { # <step> <got> <label>
	printf '\r%s[K  %s%s%s %s%s%s %s%s%s' "$ESC" "$leaf_mid" "$(spin_frame "$1")" "$reset" \
		"$bold" "$3" "$reset" "$dim" "$(human_size "$2")" "$reset"
}

animate_download() { # <label> <total> <file>
	step=0
	while :; do
		if [ -f "$3" ]; then
			got=$(wc -c <"$3" | tr -d ' ')
		else
			got=0
		fi
		case "$got" in '' | *[!0-9]*) got=0 ;; esac
		if [ "$2" -gt 0 ]; then
			draw_progress "$step" "$got" "$2" "$1"
		else
			draw_progress_unknown "$step" "$got" "$1"
		fi
		step=$((step + 1))
		nap 0.08
	done
}

animate_spinner() { # <label>
	step=0
	while :; do
		printf '\r%s[K  %s%s%s %s%s%s' "$ESC" "$leaf_mid" "$(spin_frame "$step")" "$reset" "$bold" "$1" "$reset"
		step=$((step + 1))
		nap 0.08
	done
}

stop_anim() {
	[ -n "$anim_pid" ] || return 0
	kill "$anim_pid" 2>/dev/null || true
	wait "$anim_pid" 2>/dev/null || true
	anim_pid=''
	printf '\r%s[K%s[?25h' "$ESC" "$ESC"
	cursor_hidden=0
}

# fetch <asset> <dest>：先打自建镜像（同域代理 + 边缘缓存），失败回退 GitHub 直连。
fetch() {
	if curl -fL --proto '=https' --tlsv1.2 -sS -o "$2" "$MIRROR/$1" 2>/dev/null; then
		return 0
	fi
	curl -fL --proto '=https' --tlsv1.2 -sS -o "$2" "$BASE/$1"
}

# 资产字节数（HEAD 的 Content-Length）：镜像失败试 GitHub；拿不到输出 0（进度条退化为不确定态）。
content_length() {
	for url in "$MIRROR/$1" "$BASE/$1"; do
		len=$(curl -fsSI -m 15 --proto '=https' --tlsv1.2 "$url" 2>/dev/null | tr -d '\r' | awk 'tolower($1) == "content-length:" { print $2; exit }')
		case "$len" in
		'' | *[!0-9]*) ;;
		*)
			printf '%s\n' "$len"
			return 0
			;;
		esac
	done
	printf '0\n'
}

# 校验下载：0 通过，1 跳过（旧 release 无 checksums.txt 或无该资产条目），2 失败（不匹配/缺工具）。
verify_checksums() {
	if ! fetch checksums.txt "$tmp/checksums.txt" 2>/dev/null; then
		return 1
	fi
	want=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print tolower($1); exit }' "$tmp/checksums.txt")
	[ -n "$want" ] || return 1
	got=''
	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$tmp/$asset" | awk '{ print tolower($1) }')
	elif command -v shasum >/dev/null 2>&1; then
		got=$(shasum -a 256 "$tmp/$asset" | awk '{ print tolower($1) }')
	else
		echo "找不到 sha256sum/shasum，无法校验 $asset" >&2
		return 2
	fi
	if [ "$got" != "$want" ]; then
		echo "$asset 校验和不匹配（期望 ${want}，实际 ${got}）" >&2
		return 2
	fi
	return 0
}

# try_step <标题> <命令...>：终端里在旋转指示下跑一步（输出落日志，失败才打印），返回命令退出码；
# 退出码 1 视作「跳过」不报错。无终端时直接打印标题并运行命令。
try_step() {
	t_title=$1
	shift
	if [ "$fancy" = 0 ]; then
		printf '→ %s\n' "$t_title"
		"$@"
		return $?
	fi
	"$@" >"$tmp/step.log" 2>&1 </dev/null &
	t_pid=$!
	animate_spinner "$t_title" &
	anim_pid=$!
	printf '%s[?25l' "$ESC"
	cursor_hidden=1
	if wait "$t_pid"; then t_status=0; else t_status=$?; fi
	stop_anim
	if [ "$t_status" != 0 ] && [ "$t_status" != 1 ]; then
		printf '  %s%s%s %s\n' "$red" "$cross" "$reset" "$t_title"
		sed 's/^/    /' "$tmp/step.log"
	fi
	return "$t_status"
}

setup_style

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$arch" in
arm64 | aarch64) arch=arm64 ;;
x86_64 | amd64) arch=amd64 ;;
esac

case "$os/$arch" in
darwin/arm64 | darwin/amd64 | linux/amd64) ;;
*) fail "当前平台 $os/$arch 暂无预编译产物（支持 darwin/arm64、darwin/amd64、linux/amd64；Windows 用 install.ps1）" ;;
esac

asset="tree-${os}-${arch}"

install_dir="${TREE_INSTALL_DIR:-}"
if [ -z "$install_dir" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		install_dir=/usr/local/bin
	else
		install_dir="${HOME}/.local/bin"
	fi
fi
mkdir -p "$install_dir"

tmp=$(mktemp -d)

if [ "$fancy" = 1 ]; then
	# Content-Length 在动画期间并行取，拿不到（0）就退化成不确定进度。
	content_length "$asset" >"$tmp/total" 2>/dev/null &
	len_pid=$!
	play_logo
	wait "$len_pid" 2>/dev/null || true
	total=$(cat "$tmp/total" 2>/dev/null || echo 0)
	case "$total" in '' | *[!0-9]*) total=0 ;; esac
	printf '\n  %s%sTreeAgent%s %s· World is a Tree.%s\n\n' "$bold" "$leaf_mid" "$reset" "$dim" "$reset"
else
	total=0
fi

if [ "$fancy" = 1 ]; then
	animate_download "下载 ${asset}" "$total" "$tmp/$asset" &
	anim_pid=$!
	printf '%s[?25l' "$ESC"
	cursor_hidden=1
	if fetch "$asset" "$tmp/$asset" 2>"$tmp/dl.err"; then dl_status=0; else dl_status=$?; fi
	stop_anim
	if [ "$dl_status" != 0 ]; then
		printf '  %s%s%s 下载 %s\n' "$red" "$cross" "$reset" "$asset"
		sed 's/^/    /' "$tmp/dl.err"
		fail "下载失败：$MIRROR/$asset（回退 $BASE/$asset 也失败）"
	fi
	sz=$total
	if [ "$sz" -le 0 ]; then
		sz=$(wc -c <"$tmp/$asset" 2>/dev/null | tr -d ' ')
		case "$sz" in '' | *[!0-9]*) sz=0 ;; esac
	fi
	printf '\r%s[K  %s%s%s 下载 %s %s%s%s\n' "$ESC" "$green" "$tick" "$reset" "$asset" "$dim" "$(human_size "$sz")" "$reset"
else
	printf '→ 下载 %s（latest release）\n' "$asset"
	fetch "$asset" "$tmp/$asset" ||
		fail "下载失败：$MIRROR/$asset（回退 $BASE/$asset 也失败）"
fi

if [ "$fancy" = 1 ]; then
	if try_step "校验 SHA-256" verify_checksums; then st=0; else st=$?; fi
	case "$st" in
	0) printf '  %s%s%s 校验 SHA-256 通过\n' "$green" "$tick" "$reset" ;;
	1) printf '  %s-%s %s未提供校验和，跳过校验%s\n' "$dim" "$reset" "$dim" "$reset" ;;
	*) fail "$asset 校验失败" ;;
	esac
else
	if verify_checksums; then st=0; else st=$?; fi
	[ "$st" = 0 ] || [ "$st" = 1 ] || fail "$asset 校验失败"
fi

chmod 755 "$tmp/$asset"
cp "$tmp/$asset" "$install_dir/.ta.tmp.$$"
chmod 755 "$install_dir/.ta.tmp.$$"
mv -f "$install_dir/.ta.tmp.$$" "$install_dir/ta"

ver=$("$install_dir/ta" --version 2>/dev/null || echo '版本查询失败')
if [ "$fancy" = 1 ]; then
	printf '\n  %s%s%s 已安装：%s%s%s%s（%s）%s\n' "$green" "$tick" "$reset" "$bold" "$install_dir/ta" "$reset" "$dim" "$ver" "$reset"
else
	printf '✓ 已安装：%s（%s）\n' "$install_dir/ta" "$ver"
fi

case ":${PATH}:" in
*":$install_dir:"*) ;;
*)
	if [ "$fancy" = 1 ]; then
		printf '  %s!%s %s%s 不在 PATH 中%s，请加入后重开终端：%sexport PATH="%s:$PATH"%s\n' \
			"$yellow" "$reset" "$bold" "$install_dir" "$reset" "$dim" "$install_dir" "$reset"
	else
		printf '注意：%s 不在 PATH 中，请加入后重开终端：export PATH="%s:$PATH"\n' "$install_dir" "$install_dir"
	fi
	;;
esac

if [ "$fancy" = 1 ]; then
	printf '\n  %s下一步%s  %sta tray%s%s（桌面托盘）%s · %sta web --open%s%s（headless）%s\n' \
		"$dim" "$reset" "$bold" "$reset" "$dim" "$reset" "$bold" "$reset" "$dim" "$reset"
	printf '  %s首次使用先写 ~/.config/tree/config.toml%s\n' "$dim" "$reset"
else
	printf '下一步：ta tray（桌面托盘）或 ta web --open（headless），首次使用先写 ~/.config/tree/config.toml\n'
fi
