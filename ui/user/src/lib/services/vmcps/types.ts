import type { MCPServerTool, ToolOverride, VMCP, VMCPComponent, VMCPInstance } from '../user/types';

export interface VMcpComponentView {
	key: string;
	name: string;
	icon?: string;
	description?: string;
	id?: string;
	toolOverrides?: ToolOverride[];
	toolPreview?: MCPServerTool[];
	/** Why the tunnel assigned to the component's Git-synced entry cannot be adopted. */
	tunnelAssignmentError?: string;
}

export type VMcp = VMCP;
export type VMcpComponent = VMCPComponent;

export type Point = { x: number; y: number };
export type RectLike = Pick<DOMRect, 'left' | 'top' | 'right' | 'bottom' | 'width' | 'height'>;

export type Camera = { x: number; y: number; zoom: number };

export type WorldRect = { left: number; top: number; right: number; bottom: number };

export type RowContext = {
	rowY: number;
	viewTop: number;
	viewBottom: number;
};

export type VMcpSortBy = 'name' | 'created' | 'componentServers';

export type VMcpSortDirection = 'asc' | 'desc';

export type VMcpConnectOptions = {
	onConnected?: () => void;
	onDismissed?: () => void;
	connectReturn?: 'list' | 'designer' | 'inspector';
};

export type VMcpFilterOption = { id: string; label: string; disabled?: boolean };

export type VMcpStatusFilter = 'needs-update' | 'not-configured' | 'connected' | 'not-connected';

export type VMcpFilters = {
	query?: string;
	components?: string;
	status?: string;
	creators?: string;
};

export type VMcpListVariant = 'grid' | 'table';

export type VMcpListSettings = {
	showMyVMcpsOnly: boolean;
	sortBy: VMcpSortBy;
	sortDirection: VMcpSortDirection;
	query: string;
	componentFilterBy: string;
	statusFilterBy: string;
	creatorFilterBy: string;
};

export type VMcpFilterContext = {
	instances?: VMCPInstance[];
	userId?: string;
};
