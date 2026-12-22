package main

import (
	"fmt"
	"io"
)

func runCompletionCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: imgbuild completion <bash|zsh>"
	if len(args) == 1 {
		switch args[0] {
		case "bash":
			fmt.Fprint(stdout, bashCompletion)
			return 0
		case "zsh":
			fmt.Fprint(stdout, zshCompletion)
			return 0
		case "-h", "-help", "--help":
			fmt.Fprintln(stdout, usage)
			return 0
		}
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

const bashCompletion = `_imgbuild() {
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
`

const zshCompletion = `_imgbuild() {
    local -a common
    common=( '(-h -help --help)'{-h,-help,--help}'[Show help]' )
    if (( CURRENT == 2 )); then
        _values 'command' init build validate version completion help
        return
    fi

    case $words[2] in
        build|validate)
            local cmd=$words[2]
            common+=( '*'{-var-file,--var-file}'[Read variable overrides]:override file:_files' '*'{-var,--var}'[Override a variable]:key=value:' )
            if [[ $cmd == build ]]; then
                common+=(
                    {-cache-dir,--cache-dir}'[Override cache directory]:directory:_files -/'
                    {-no-qemu,--no-qemu}'[Disable QEMU setup]'
                    {-backend,--backend}'[Set execution backend]:backend:(native vm)'
                    {-vm-kernel,--vm-kernel}'[Override VM kernel]:kernel:_files'
                    {-vm-initramfs,--vm-initramfs}'[Override VM initramfs]:initramfs:_files'
                )
            else
                common+=( {-json,--json}'[Print resolved JSON]' {-schema,--schema}'[Check the bundled schema]' )
            fi
            shift words
            (( CURRENT-- ))
            _arguments -S "$common[@]" '1:config file:_files' ;;
        init)
            shift words
            (( CURRENT-- ))
            _arguments -S "$common[@]" '1:config file:_files' ;;
        completion) _values 'shell' bash zsh ;;
    esac
}
compdef _imgbuild imgbuild
`
