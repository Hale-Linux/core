# Completions for the hale command.
function __hale_say --description 'Turkish or English, like the command itself'
    if string match -qr '^tr(_|$)' -- (string split -f1 : -- $LANGUAGE $LC_ALL $LC_MESSAGES $LANG)[1]
        echo $argv[1]
    else
        echo $argv[2]
    end
end

complete -c hale -f
set -l first 'not __fish_seen_subcommand_from status ask flow undo mode lock update rollback log help'
complete -c hale -n $first -a status -d (__hale_say 'Durumu gösterir' 'Show how things are')
complete -c hale -n $first -a ask -d (__hale_say 'Yardımcıya sorar, iş verir' 'Ask the assistant, give it work')
complete -c hale -n $first -a flow -d (__hale_say 'Son yapılanları gösterir' 'Show what was done lately')
complete -c hale -n $first -a undo -d (__hale_say 'Bir işi geri alır' 'Take something back')
complete -c hale -n $first -a mode -d (__hale_say 'Yardımcının yetkisi' 'What the assistant may do')
complete -c hale -n $first -a lock -d (__hale_say 'Yardımcıyı hemen kilitler' 'Lock the assistant at once')
complete -c hale -n $first -a update -d (__hale_say 'Sistemin yeni sürümünü indirir' 'Download the new version of the system')
complete -c hale -n $first -a rollback -d (__hale_say 'Sistemin önceki sürümüne döner' 'Go back to the previous version of the system')
complete -c hale -n $first -a log -d (__hale_say 'Yapılanların ayrıntılı kaydı' 'The detailed record')
complete -c hale -n '__fish_seen_subcommand_from undo' -k -a '(hale _undoable 2>/dev/null)'
complete -c hale -n '__fish_seen_subcommand_from mode' -a locked -d (__hale_say 'Sisteme dokunamaz' 'Cannot touch the system')
complete -c hale -n '__fish_seen_subcommand_from mode' -a hybrid -d (__hale_say 'Sisteme dokunan işlerde sorar' 'Asks about everything that touches the system')
complete -c hale -n '__fish_seen_subcommand_from mode' -a autonomous -d (__hale_say 'Kendi başına çalışır' 'Works on its own')
complete -c hale -n '__fish_seen_subcommand_from log' -l json -d (__hale_say 'Satır başına bir JSON' 'One JSON object per line')
