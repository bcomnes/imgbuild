_imgbuild() {
    local -a common
    common=( '(-h -help --help)'{-h,-help,--help}'[Show help]' )
    if (( CURRENT == 2 )); then
        _values 'command' init build validate cache version completion help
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
        cache)
            shift words
            (( CURRENT-- ))
            local -a cache_opts cache_sub_opts
            cache_opts=(
                "$common[@]"
                {-cache-dir,--cache-dir}'[Override cache directory]:directory:_files -/'
            )
            local sub='' i
            for (( i = 2; i < CURRENT; i++ )); do
                case "$words[i]" in
                    -cache-dir|--cache-dir) (( i++ )) ;;
                    -*) ;;
                    *) sub=$words[i]; break ;;
                esac
            done
            if [[ -z $sub ]]; then
                _arguments -C -S "$cache_opts[@]" '1:subcommand:(dir info stats list ls clear help)' '*::arg:->args'
                return
            fi
            cache_sub_opts=( "$cache_opts[@]" )
            case "$sub" in
                dir)
                    ;;
                info)
                    cache_sub_opts+=(
                        {-json,--json}'[Print cache info as JSON]'
                        {-checksum,--checksum}'[Compute SHA-256 digest for a file entry]'
                    )
                    ;;
                stats)
                    cache_sub_opts+=(
                        '*'{-type,--type}'[Filter by cache category]:category:(images vm qemu qemu-system apk)'
                        {-json,--json}'[Print cache stats as JSON]'
                    )
                    ;;
                list|ls)
                    cache_sub_opts+=(
                        '*'{-type,--type}'[Filter by cache category]:category:(images vm qemu qemu-system apk)'
                        {-sort,--sort}'[Sort order]:sort:(category name size modified)'
                        {-json,--json}'[Print entries as JSON]'
                    )
                    ;;
                clear)
                    cache_sub_opts+=(
                        '*'{-type,--type}'[Filter by cache category]:category:(images vm qemu qemu-system apk)'
                        {-older-than,--older-than}'[Only remove entries older than duration]:duration:'
                        {-dry-run,--dry-run}'[Show what would be removed without deleting]'
                        {-json,--json}'[Print result as JSON]'
                    )
                    ;;
            esac
            shift words
            (( CURRENT-- ))
            _arguments -S "$cache_sub_opts[@]" ;;
        init)
            shift words
            (( CURRENT-- ))
            _arguments -S "$common[@]" '1:config file:_files' ;;
        completion) _values 'shell' bash zsh ;;
    esac
}
compdef _imgbuild imgbuild
