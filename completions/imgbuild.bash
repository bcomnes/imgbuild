_imgbuild() {
    local cur prev cmd prefix flags
    COMPREPLY=()
    cur=${COMP_WORDS[COMP_CWORD]}
    prev=${COMP_WORDS[COMP_CWORD-1]}
    cmd=${COMP_WORDS[1]}

    if (( COMP_CWORD == 1 )); then
        COMPREPLY=( $(compgen -W 'init build validate version completion help' -- "$cur") )
        return
    fi

    case "$cmd" in
        build) flags='var-file var cache-dir no-qemu backend vm-kernel vm-initramfs' ;;
        validate) flags='var-file var json schema' ;;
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
