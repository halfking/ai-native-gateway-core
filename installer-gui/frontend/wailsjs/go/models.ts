export namespace main {
	
	export class InstallConfig {
	    mode: string;
	    installPath: string;
	    port: string;
	    adminUser: string;
	    adminPass: string;
	    dataDir: string;
	
	    static createFrom(source: any = {}) {
	        return new InstallConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mode = source["mode"];
	        this.installPath = source["installPath"];
	        this.port = source["port"];
	        this.adminUser = source["adminUser"];
	        this.adminPass = source["adminPass"];
	        this.dataDir = source["dataDir"];
	    }
	}
	export class InstallProgress {
	    step: number;
	    total: number;
	    message: string;
	    success: boolean;
	    error: string;
	
	    static createFrom(source: any = {}) {
	        return new InstallProgress(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.step = source["step"];
	        this.total = source["total"];
	        this.message = source["message"];
	        this.success = source["success"];
	        this.error = source["error"];
	    }
	}

}

