_imgbuild() {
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
