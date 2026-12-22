_imgbuild() {
    local cur prev cmd prefix flags
    COMPREPLY=()
    cur=${COMP_WORDS[COMP_CWORD]}
    prev=${COMP_WORDS[COMP_CWORD-1]}
    cmd=${COMP_WORDS[1]}

    if (( COMP_CWORD == 1 )); then
        COMPREPLY=( $(compgen -W 'init build validate cache version completion help' -- "$cur") )
        return
    fi

    case "$cmd" in
        build) flags='var-file var cache-dir no-qemu backend vm-kernel vm-initramfs' ;;
        validate) flags='var-file var json schema' ;;
        cache)
            local sub='' i
            for (( i = 2; i < COMP_CWORD; i++ )); do
                case "${COMP_WORDS[i]}" in
                    -cache-dir|--cache-dir) (( i++ )) ;;
                    -*) ;;
                    *) sub=${COMP_WORDS[i]}; break ;;
                esac
            done

            if [[ $cur == -*=* ]]; then
                prev=${cur%%=*}
                prefix=$prev=
                cur=${cur#*=}
            elif [[ $prev == = ]]; then
                prev=${COMP_WORDS[COMP_CWORD-2]}
            elif [[ $cur == = ]]; then
                cur=''
            fi

            case "${prev#-}" in
                -cache-dir|cache-dir)
                    local path
                    while IFS= read -r path; do COMPREPLY+=("$prefix$path"); done < <(compgen -d -- "$cur")
                    return ;;
                -type|type)
                    local cat_prefix='' cat_cur=$cur cat
                    if [[ $cur == *,* ]]; then
                        cat_prefix=${cur%,*},
                        cat_cur=${cur##*,}
                    fi
                    for cat in $(compgen -W 'images vm qemu qemu-system apk' -- "$cat_cur"); do
                        COMPREPLY+=("$prefix$cat_prefix$cat")
                    done
                    return ;;
                -sort|sort)
                    local sort_field
                    for sort_field in $(compgen -W 'category name size modified' -- "$cur"); do
                        COMPREPLY+=("$prefix$sort_field")
                    done
                    return ;;
                -older-than|older-than) return ;;
            esac

            if [[ -z $sub ]]; then
                if [[ $cur == -* ]]; then
                    local dash=-
                    [[ $cur == --* ]] && dash=--
                    for flag in cache-dir help; do
                        [[ $dash$flag == "$cur"* ]] && COMPREPLY+=("$dash$flag")
                    done
                else
                    COMPREPLY=( $(compgen -W 'dir info stats list ls clear help' -- "$cur") )
                fi
                return
            fi

            case "$sub" in
                dir) flags='cache-dir' ;;
                info) flags='cache-dir json checksum' ;;
                stats) flags='cache-dir type json' ;;
                list|ls) flags='cache-dir type sort json' ;;
                clear) flags='cache-dir type older-than dry-run json' ;;
                *) return ;;
            esac

            if [[ $cur == -* && $prev != -- ]]; then
                local flag dash=-
                [[ $cur == --* ]] && dash=--
                for flag in $flags help; do
                    [[ $dash$flag == "$cur"* ]] && COMPREPLY+=("$dash$flag")
                done
            fi
            return ;;
        init) ;;
        completion)
            COMPREPLY=( $(compgen -W 'bash zsh' -- "$cur") )
            return ;;
        *) return ;;
    esac

    # Bash normally splits words at '=', but users can change COMP_WORDBREAKS.
    if [[ $cur == -*=* ]]; then
        prev=${cur%%=*}
        prefix=$prev=
        cur=${cur#*=}
    elif [[ $prev == = ]]; then
        prev=${COMP_WORDS[COMP_CWORD-2]}
    elif [[ $cur == = ]]; then
        cur=''
    fi

    case "${prev#-}" in
        -var-file|var-file|-vm-kernel|vm-kernel|-vm-initramfs|vm-initramfs) ;;
        -cache-dir|cache-dir)
            local path
            while IFS= read -r path; do COMPREPLY+=("$prefix$path"); done < <(compgen -d -- "$cur")
            return ;;
        -backend|backend)
            local backend
            for backend in $(compgen -W 'native vm' -- "$cur"); do COMPREPLY+=("$prefix$backend"); done
            return ;;
        -var|var) return ;;
        *)
            if [[ $cur == -* && $prev != -- ]]; then
                local flag dash=-
                [[ $cur == --* ]] && dash=--
                for flag in $flags help; do
                    [[ $dash$flag == "$cur"* ]] && COMPREPLY+=("$dash$flag")
                done
                return
            fi ;;
    esac

    local path
    while IFS= read -r path; do COMPREPLY+=("$prefix$path"); done < <(compgen -f -- "$cur")
}
complete -o filenames -F _imgbuild imgbuild
