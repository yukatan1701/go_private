# Go Types Allocation

This guide will help you to investigate how many objects of different types were allocated during program execution. You can trace allocation call sites as well.

1. Compile with ldflags and `GOEXPERIMENT` set:
```
GOEXPERIMENT=typealloc go build -a -ldflags=all=-debugtypes=4 -o ./binary 2>types.txt
```

**IMPORTANT**: save `types.txt` somewhere, we will need this file!
If you have a long mixed output, you can select only the following lines:
```
grep -E "^index=" ./types.txt > filtered.txt
```

2. Run a program binary.
```
GODEBUG=tracetypealloc=1 ./binary
```

**Note**: `GODEBUG=tracetypealloc=1` is not necessary if you don't need to collect a trace further. But set it in advance if you want to collect a trace without re-running the binary. 

3. Send a request to collect allocation statistics for all types:
```
curl 'http://localhost:6060/debug/pprof/typealloc?seconds=1' > typealloc.dump
```

4. Generate a report (`types.txt` is the file from the step 1):
```
go tool typealloc types.txt typealloc.dump
```
Generate in CSV format ("|"-separated since go types may contain commas):
```
go tool typealloc -csv table.csv types.txt typealloc.dump > /dev/null
```

```
Report structure:
ALLOCATIONS  OBJECTS  SLICE_BACKING  BYTES       OBJECT_BYTES  SLICE_BACKING_BYTES  INDEX  HASH        SIZE    POINTERS  TYPE 
38418        38418    0              3073440     3073440       0                    150    0x96671313  80      true      command-line-arguments.JSONNode
25664        25658    6              842624      841616        1008                 213    0x9097a863  16      true      string
15448        15448    0              988672      988672        0                    1622   0x10379afc  56      true      encoding/gob.encoderState
...
```

`ALLOCATIONS` - number of allocated objects. Includes both regular objects and slices of these objects.
`OBJECTS` - number of allocated regular objects.
`SLICE_BACKING` - number of allocated slices.
`BYTES` - total number of allocated bytes. A size of each object is a span.elemsize (i.e. includes rounding).
`OBJECT_BYTES` - number of allocated bytes for regular objects.
`SLICE_BACKING_BYTES` - number of allocated bytes for slices.
`INDEX` - index of the type in a per-P type array.  
`HASH` - type hash.
`SIZE` - size of each type known in compile time.
`POINTERS` - if the object is scannable.
`TYPE` - type name.

5. Select a type hash to trace. Collect a trace:
```
curl 'http://localhost:6060/debug/pprof/trace?seconds=3&typehash=0x96671313' > allocs.trace
```

To trace an unknown type:
```
curl 'http://localhost:6060/debug/pprof/trace?seconds=3&typehash=unknown' > unknown.trace
```


6. Generate an allocation report (in case of several traces, see a note below):
```
go tool trace -profextra=typealloc -depth=5 -typenamesfile=types.txt ./allocs.trace
```

`depth` is a maximum frame number for each stack in the report. Don't set it if you want to see a full call stack.

**Note**: if you have been collected several traces and want to see a merged report, do the following:
a. Create a new file with trace file names. Example:
```
# file: traces.list
trace1.out
trace2.out
...
traceN.out
```
b. Use a `-tracelistfile` flag and pass the filename. Use `/dev/null` instead of a single trace name:
```
go tool trace -profextra=typealloc -depth=5 -typenamesfile=types.txt -tracelistfile=traces.list /dev/null
```

7. There are two sections for each type in the report: for regular objects and for slices:
```
========== TYPE 0x651d6272 (name=uint8): slices ==========
Slice size to number (slot sizes):
    5 bytes: 1 objects
    6 bytes: 9 objects
    8 bytes: 15 objects
    9 bytes: 4 objects
    16 bytes: 916 objects
    32 bytes: 919 objects
	....
Slice size to number (actual sizes):
    5 bytes: 1 objects
    6 bytes: 9 objects
    8 bytes: 15 objects
    9 bytes: 4 objects
    16 bytes: 916 objects
    30 bytes: 4 objects
    32 bytes: 915 objects
    ...
    ....
Slice allocation call sites:
Stack 0: 15922 allocations
    #0 runtime.growslice:273    /home/jlapenko/golang/src/runtime/slice.go:273
    #1 encoding/gob.(*encBuffer).WriteString:60    /home/jlapenko/golang/src/encoding/gob/encode.go:60
    #2 encoding/gob.encString:256    /home/jlapenko/golang/src/encoding/gob/encode.go:256
    #3 encoding/gob.(*Encoder).encodeStruct:328    /home/jlapenko/golang/src/encoding/gob/encode.go:328
    #4 encoding/gob.encOpFor.func4:546    /home/jlapenko/golang/src/encoding/gob/encode.go:546
    #5 encoding/gob.(*Encoder).encodeArray:351    /home/jlapenko/golang/src/encoding/gob/encode.go:351
Stack 1: 13025 allocations
    #0 runtime.growslice:273    /home/jlapenko/golang/src/runtime/slice.go:273
	...
	
========== TYPE 0x96671313 (name=command-line-arguments.JSONNode): regular objects ==========
Object size to number (slot sizes):
    80 bytes: 38418 objects
Object size to number (actual sizes):
    80 bytes: 38418 objects
Object allocation call sites:
Stack 0: 76830 allocations
    #0 reflect.unsafe_New:1779    /home/jlapenko/golang/src/runtime/malloc.go:1779
    #1 reflect.New:3021    /home/jlapenko/golang/src/reflect/value.go:3021
    #2 encoding/gob.decAlloc:229    /home/jlapenko/golang/src/encoding/gob/decode.go:229
    #3 encoding/gob.(*Decoder).decodeArrayHelper:563    /home/jlapenko/golang/src/encoding/gob/decode.go:563
    #4 encoding/gob.(*Decoder).decodeSlice:667    /home/jlapenko/golang/src/encoding/gob/decode.go:667
    #5 encoding/gob.(*Decoder).decOpFor.func3:885    /home/jlapenko/golang/src/encoding/gob/decode.go:885
Stack 1: 76830 allocations
    #0 reflect.unsafe_New:1779    /home/jlapenko/golang/src/runtime/malloc.go:1779
    #1 reflect.New:3021    /home/jlapenko/golang/src/reflect/value.go:3021
    #2 encoding/json.indirect:477    /home/jlapenko/golang/src/encoding/json/decode.go:477
    ...
```
