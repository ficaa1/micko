#!/usr/bin/env fish
# Usage: site/capture.fish [name...]
#
# Records the terminal screens the site shows into site/screens/NAME.ans,
# then rebuilds site/screens.js. Each shot starts `micko --demo` fresh in a
# detached tmux session with an empty HOME, sends keys and saves the pane
# with its colours. With names, only those shots are recorded. NAME_s is the
# same shot on a narrow terminal, for phones.
# Needs tmux, node and dist/micko (make build).

set -l root (path resolve (status dirname)/..)
set -g bin $root/dist/micko
set -g out $root/site/screens
set -g only $argv
set -g sess micko-site
set -g home (mktemp -d)

test -x $bin; or begin
    echo "no $bin: run make build" >&2
    exit 1
end

function start -a skin cols rows extra
    tmux kill-session -t $sess 2>/dev/null
    tmux -f /dev/null new-session -d -s $sess -x $cols -y $rows \
        "env HOME=$home XDG_CONFIG_HOME=$home/.config COLORTERM=truecolor TERM=xterm-256color $bin --demo $extra --skin $skin"
    tmux set -t $sess default-terminal tmux-256color >/dev/null
    tmux set -ga terminal-overrides ",*:RGB" >/dev/null
    sleep 2
end

function keys
    for k in $argv
        tmux send-keys -t $sess $k
        sleep 0.35
    end
end

function save -a name
    sleep 0.9
    tmux capture-pane -t $sess -e -p >$out/$name.ans
    if not test -s $out/$name.ans
        echo "$name: nothing recorded" >&2
        exit 1
    end
    echo "  $name"
end

function wanted -a name
    test (count $only) -eq 0; or contains -- $name $only
end

# shot NAME ROWS KEY...: the pane after the keys, 100 and 62 columns wide.
function shot -a name rows
    wanted $name; or return 0
    for size in 100: 62:_s
        set -l at (string split : $size)
        start micko-dark $at[1] $rows ''
        keys $argv[3..]
        save $name$at[2]
    end
end

# failure: the screens that follow demo-nightly-report, from one session per
# width so their timestamps agree.
function failure
    wanted failure; or return 0
    for size in 100: 62:_s
        set -l at (string split : $size)
        start micko-dark $at[1] 12 ''
        keys / 'phase=failed nightly' Enter
        save filter$at[2]
        for step in 'timeline 15 T' 'explain 25 X' 'podlog 14 l' 'logs 24 Escape Escape l'
            set -l s (string split ' ' $step)
            tmux resize-window -t $sess -x $at[1] -y $s[2]
            keys $s[3..]
            save $s[1]$at[2]
        end
    end
end

# skin NAME: the workflow list in a skin.
function skin -a name
    wanted skin_$name; or return 0
    start $name 124 32 ''
    keys Down Down
    save skin_$name
end

# typed NAME ROWS TEXT: the filter line open as NAME_00, then one capture per
# character of TEXT.
function typed -a name rows text
    wanted $name; or return 0
    start micko-dark 100 $rows ''
    keys /
    save {$name}_00
    for i in (seq (string length -- $text))
        tmux send-keys -t $sess -l (string sub -s $i -l 1 -- $text)
        sleep 0.25
        save (printf '%s_%02d' $name $i)
    end
end

# anim NAME SECONDS FLAG: Mićko's routine, captured ten times a second. Distinct
# screens are kept as NAME_000, NAME_001, ...; NAME.seq lists "seconds frame"
# at every change.
function anim -a name secs flag
    wanted $name; or return 0
    set -l old $out/{$name}_*.ans
    rm -f $old $out/$name.seq
    start micko-dark 124 40 $flag
    set -l t0 (perl -MTime::HiRes=time -e 'print time')
    set -l hashes
    set -l last ''
    while true
        set -l now (perl -MTime::HiRes=time -e 'print time')
        set -l t (math "$now - $t0")
        test $t -lt $secs; or break
        set -l screen (tmux capture-pane -t $sess -e -p | string collect)
        set -l h (printf '%s' $screen | $md5)
        set -l n (contains -i -- $h $hashes)
        if test -z "$n"
            set -a hashes $h
            set n (count $hashes)
            printf '%s\n' $screen >$out/(printf '%s_%03d' $name (math $n - 1)).ans
        end
        set -l frame (printf '%s_%03d' $name (math $n - 1))
        if test $frame != $last
            printf '%.2f %s\n' $t $frame >>$out/$name.seq
            set last $frame
        end
        sleep 0.1
    end
    echo "  $name: "(count $hashes)" frames over $secs"s
end

# md5 on macOS, md5sum on Linux.
set -g md5 md5 -q
command -q md5; or set md5 md5sum

mkdir -p $out
echo "recording with "($bin --version)

typed typing 19 'phase=failed nightly'
failure
shot events 16 E
shot marks 19 Down Space Down Space Down Space
shot cron 12 : cron Enter
for name in micko-dark micko-light catppuccin-mocha catppuccin-latte gruvbox-dark gruvbox-light nord dracula \
        tokyo-night solarized-dark solarized-light one-dark rose-pine rose-pine-dawn monokai
    skin $name
end
anim perch 42 --mascot

tmux kill-session -t $sess 2>/dev/null
rm -rf $home
node $root/site/screens.mjs
